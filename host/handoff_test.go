package main

import (
	"context"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// A run past the deadline returns a handle for fetching its output.
func TestASlowRunIsHandedOffAndItsResultFetched(t *testing.T) {
	c := startServer(t, true, accept)
	identity := c.stagePackage(writePackage(t, `apiVersion: primitives.telara.dev/v3
kind: Primitive
metadata: {publisher: example.test, name: slow, version: 1.0.0, description: A slow primitive}
execution: {entrypoint: main.sh}
`, "echo finished-output\n"))
	old := handoffAfter
	handoffAfter = 10 * time.Millisecond // compiling the interpreter alone takes longer
	t.Cleanup(func() { handoffAfter = old })

	first := c.call("tools/call", map[string]any{"name": "tap_run", "arguments": identity})
	text := toolText(t, first)
	key := regexp.MustCompile(`run "(held-[^"]+)"`).FindStringSubmatch(text)
	if first["isError"] == true || len(key) != 2 || !strings.Contains(text, "tap_result") {
		t.Fatalf("no handoff: %#v", first)
	}
	handoffAfter = time.Minute
	result := c.call("tools/call", map[string]any{"name": "tap_result", "arguments": map[string]any{"run": key[1]}})
	if out := toolText(t, result); result["isError"] == true || !strings.Contains(out, "finished-output") || !strings.Contains(out, "[run ") {
		t.Fatalf("result = %#v", result)
	}
	again := c.call("tools/call", map[string]any{"name": "tap_result", "arguments": map[string]any{"run": key[1]}})
	if again["isError"] != true {
		t.Fatalf("a fetched result was returned twice: %#v", again)
	}
}

func TestTapResultForAnUnknownRunSaysSo(t *testing.T) {
	c := startServer(t, true, accept)
	r := c.call("tools/call", map[string]any{"name": "tap_result", "arguments": map[string]any{"run": "held-0-0"}})
	if r["isError"] != true || !strings.Contains(toolText(t, r), "no run") {
		t.Fatalf("unknown run = %#v", r)
	}
}

func TestAPromptAfterHandoffIsBounded(t *testing.T) {
	old := handoffPromptWait
	handoffPromptWait = 10 * time.Millisecond
	t.Cleanup(func() { handoffPromptWait = old })
	var handed atomic.Pointer[time.Time]
	handoffTime := time.Now()
	handed.Store(&handoffTime)
	never := make(chan struct{})
	t.Cleanup(func() { close(never) })
	a := boundedAfterHandoff(func(Ask) Grant { <-never; return Grant{OK: true} }, &handed)
	if g := a(Ask{}); g.OK || !strings.Contains(g.Reason, "timed out") {
		t.Fatalf("unanswered prompt result = %+v", g)
	}
}

func TestPromptOpenedLongAfterHandoffHasItsOwnWindow(t *testing.T) {
	var handed atomic.Pointer[time.Time]
	at := time.Now().Add(-2 * handoffPromptWait)
	handed.Store(&at)
	approve := boundedAfterHandoff(func(Ask) Grant { return Grant{OK: true, Limit: 1} }, &handed)
	if g := approve(Ask{}); !g.OK {
		t.Fatalf("new approval was refused: %+v", g)
	}
	choose := boundedChooseAfterHandoff(func(Pick) (string, bool) { return "chosen", true }, &handed)
	if value, ok := choose(Pick{}); !ok || value != "chosen" {
		t.Fatalf("new choice = %q, %v", value, ok)
	}
}

func TestPromptAlreadyOpenWhenHandoffOccursIsBounded(t *testing.T) {
	old := handoffPromptWait
	handoffPromptWait = 10 * time.Millisecond
	t.Cleanup(func() { handoffPromptWait = old })
	var handed atomic.Pointer[time.Time]
	started, release := make(chan struct{}), make(chan struct{})
	t.Cleanup(func() { close(release) })
	a := boundedAfterHandoff(func(Ask) Grant {
		close(started)
		<-release
		return Grant{OK: true}
	}, &handed)
	result := make(chan Grant, 1)
	go func() { result <- a(Ask{}) }()
	<-started
	handoffTime := time.Now()
	handed.Store(&handoffTime)
	select {
	case g := <-result:
		if g.OK || !strings.Contains(g.Reason, "timed out") {
			t.Fatalf("handoff prompt result = %+v", g)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("open prompt was not bounded after handoff")
	}
}

func TestLateApprovalAndChoiceAfterHandoffAreRefused(t *testing.T) {
	old := handoffPromptWait
	handoffPromptWait = 10 * time.Millisecond
	t.Cleanup(func() { handoffPromptWait = old })
	var handed atomic.Pointer[time.Time]
	handoffTime := time.Now()
	handed.Store(&handoffTime)
	approve := boundedAfterHandoff(func(Ask) Grant {
		time.Sleep(30 * time.Millisecond)
		return Grant{OK: true, Limit: 1}
	}, &handed)
	if g := approve(Ask{}); g.OK || !strings.Contains(g.Reason, "timed out") {
		t.Fatalf("late approval = %+v", g)
	}
	choose := boundedChooseAfterHandoff(func(Pick) (string, bool) {
		time.Sleep(30 * time.Millisecond)
		return "chosen", true
	}, &handed)
	if value, ok := choose(Pick{}); ok || value != "" {
		t.Fatalf("late choice = %q, %v", value, ok)
	}
}

func TestHandoffTimeoutCancelsBothPromptTypes(t *testing.T) {
	old := handoffPromptWait
	handoffPromptWait = 10 * time.Millisecond
	t.Cleanup(func() { handoffPromptWait = old })
	var handed atomic.Pointer[time.Time]
	at := time.Now()
	handed.Store(&at)
	approvalCancelled := make(chan struct{})
	approve := boundedAfterHandoff(func(a Ask) Grant {
		<-a.ctx.Done()
		close(approvalCancelled)
		return Grant{}
	}, &handed)
	if g := approve(Ask{}); g.OK {
		t.Fatal("expired approval succeeded")
	}
	select {
	case <-approvalCancelled:
	case <-time.After(time.Second):
		t.Fatal("approval context was not cancelled")
	}
	choiceCancelled := make(chan struct{})
	choose := boundedChooseAfterHandoff(func(p Pick) (string, bool) {
		<-p.ctx.Done()
		close(choiceCancelled)
		return "", false
	}, &handed)
	if _, ok := choose(Pick{}); ok {
		t.Fatal("expired choice succeeded")
	}
	select {
	case <-choiceCancelled:
	case <-time.After(time.Second):
		t.Fatal("choice context was not cancelled")
	}
}

func TestPromptParentCancellationRefusesWithoutWaitingForClient(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var handed atomic.Pointer[time.Time]
	started, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	approve := boundedAfterHandoff(func(Ask) Grant {
		close(started)
		<-release
		return Grant{OK: true}
	}, &handed)
	result := make(chan Grant, 1)
	go func() { result <- approve(Ask{ctx: ctx}) }()
	<-started
	cancel()
	select {
	case g := <-result:
		if g.OK || !strings.Contains(g.Reason, "cancelled") {
			t.Fatalf("cancelled approval = %+v", g)
		}
	case <-time.After(time.Second):
		t.Fatal("cancelled parent did not end approval")
	}
}

func TestCancelledParentCannotRaceWithApproval(t *testing.T) {
	for i := 0; i < 100; i++ {
		ctx, cancel := context.WithCancel(context.Background())
		var handed atomic.Pointer[time.Time]
		started := make(chan struct{})
		approve := boundedAfterHandoff(func(a Ask) Grant {
			close(started)
			<-a.ctx.Done()
			return Grant{OK: true, Limit: 1}
		}, &handed)
		result := make(chan Grant, 1)
		go func() { result <- approve(Ask{ctx: ctx}) }()
		<-started
		cancel()
		if g := <-result; g.OK {
			t.Fatalf("cancelled approval succeeded on iteration %d", i)
		}
	}
}
