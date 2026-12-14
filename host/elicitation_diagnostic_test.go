package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestElicitationPreservesClientFailureClass(t *testing.T) {
	cases := []struct {
		name   string
		result string
		rpcErr *rpcError
		want   string
	}{
		{name: "client error", rpcErr: &rpcError{Code: -32600, Message: "private detail"}, want: "error to the approval request (code -32600)"},
		{name: "decline", result: `{"action":"decline"}`, want: "cannot tell whether a person saw"},
		{name: "cancel", result: `{"action":"cancel"}`, want: "cancelled the approval request"},
		{name: "missing approval", result: `{"action":"accept","content":{}}`, want: "without an approval value"},
		{name: "unchecked", result: `{"action":"accept","content":{"approve":false}}`, want: "unapproved form"},
		{name: "zero limit", result: `{"action":"accept","content":{"approve":true,"limit":0}}`, want: "invalid approval limit"},
		{name: "negative limit", result: `{"action":"accept","content":{"approve":true,"limit":-2}}`, want: "invalid approval limit"},
		{name: "unknown action", result: `{"action":"later"}`, want: "unsupported approval action"},
		{name: "malformed", result: `"invalid"`, want: "invalid approval response"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reader, writer := io.Pipe()
			s := &server{out: writer, pending: map[int]chan rpcMessage{}}
			done := make(chan Grant, 1)
			go func() { done <- s.elicit(Ask{Primitive: "test", Kind: "write", Effect: "write"}) }()
			scanner := bufio.NewScanner(reader)
			if !scanner.Scan() {
				t.Fatal("approval request was not emitted")
			}
			var request struct {
				ID int `json:"id"`
			}
			if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
				t.Fatal(err)
			}
			id, _ := json.Marshal(request.ID)
			raw := json.RawMessage(id)
			s.deliver(rpcMessage{ID: &raw, Result: json.RawMessage(tc.result), Error: tc.rpcErr})
			grant := <-done
			if grant.OK || !strings.Contains(grant.Reason, tc.want) || strings.Contains(grant.Reason, "private detail") {
				t.Fatalf("grant = %+v", grant)
			}
			reader.Close()
			writer.Close()
		})
	}
}

func TestClosedClientRefusesWithoutClaimingAPersonDeclined(t *testing.T) {
	s := &server{closed: true}
	g := s.elicit(Ask{Primitive: "test", Kind: "write", Effect: "write"})
	if g.OK || !strings.Contains(g.Reason, "without a client response") {
		t.Fatalf("closed client result = %+v", g)
	}
}

func TestAlreadyCancelledPromptIsNeverSent(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var out bytes.Buffer
	s := &server{out: &out, pending: map[int]chan rpcMessage{}}
	grant := s.elicit(Ask{Primitive: "test", Kind: "write", Effect: "write", ctx: ctx})
	if grant.OK || out.Len() != 0 || len(s.pending) != 0 {
		t.Fatalf("cancelled prompt was sent: grant=%+v output=%q pending=%d", grant, out.String(), len(s.pending))
	}
}

func TestExpiredElicitationCancelsClientRequestAndDropsLateAnswer(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	s := &server{out: writer, pending: map[int]chan rpcMessage{}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan Grant, 1)
	go func() { done <- s.elicit(Ask{Primitive: "test", Kind: "write", Effect: "write", ctx: ctx}) }()
	scanner := bufio.NewScanner(reader)
	if !scanner.Scan() {
		t.Fatal("approval request was not emitted")
	}
	var request struct {
		ID int `json:"id"`
	}
	if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
		t.Fatal(err)
	}
	cancel()
	if !scanner.Scan() {
		t.Fatal("cancellation was not emitted")
	}
	var notification struct {
		Method string `json:"method"`
		Params struct {
			RequestID int `json:"requestId"`
		} `json:"params"`
	}
	if err := json.Unmarshal(scanner.Bytes(), &notification); err != nil {
		t.Fatal(err)
	}
	if notification.Method != "notifications/cancelled" || notification.Params.RequestID != request.ID {
		t.Fatalf("cancellation = %+v", notification)
	}
	grant := <-done
	if grant.OK || !strings.Contains(grant.Reason, "without a client response") {
		t.Fatalf("grant = %+v", grant)
	}
	id, _ := json.Marshal(request.ID)
	raw := json.RawMessage(id)
	s.deliver(rpcMessage{ID: &raw, Result: json.RawMessage(`{"action":"accept","content":{"approve":true}}`)})
	if len(s.pending) != 0 {
		t.Fatalf("pending requests retained after cancellation: %d", len(s.pending))
	}
}

func TestRefusedPromptIsVisibleEvenWhenGuestHidesIt(t *testing.T) {
	dir := inDir(t)
	c := startServer(t, true, decline)
	pkg := writePackage(t, writeManifest, writeScript)
	trustTestPackage(t, pkg)
	out := c.run(pkg)
	if !strings.Contains(out, "client declined the approval request") || !strings.Contains(out, "cannot tell whether a person saw") {
		t.Fatalf("missing approval explanation: %s", out)
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "out")); len(entries) != 0 {
		t.Fatal("declined write ran")
	}
}

func TestReplyNamesMissingPromptOnlyForApprovalRefusals(t *testing.T) {
	cases := []struct {
		name string
		res  Result
		want bool
	}{
		{name: "non approval refusal", res: Result{Refused: 1}},
		{name: "mixed results", res: Result{Ran: 1, Refused: 1, Gated: 1}, want: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var out bytes.Buffer
			s := &server{out: &out}
			id := json.RawMessage(`1`)
			s.replyRun(&id, &tc.res, nil, false)
			got := out.String()
			if strings.Contains(got, "client cannot show an approval prompt") != tc.want {
				t.Fatalf("incorrect approval explanation: %s", got)
			}
			if strings.Contains(got, "every change was refused") {
				t.Fatalf("claimed every change was refused: %s", got)
			}
		})
	}
}

func TestNestedApprovalFailureMakesToolResultAnError(t *testing.T) {
	var out bytes.Buffer
	s := &server{out: &out}
	id := json.RawMessage(`1`)
	result := &Result{Children: []ChildRun{{Alias: "outer", Children: []ChildRun{{Alias: "inner", ApprovalFailures: []string{"client declined the approval request"}}}}}}
	s.replyRun(&id, result, nil, true)
	var response struct {
		Result struct {
			IsError bool `json:"isError"`
			Content []struct {
				Text string `json:"text"`
			} `json:"content"`
		} `json:"result"`
	}
	if err := json.Unmarshal(out.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if !response.Result.IsError || len(response.Result.Content) != 1 || !strings.Contains(response.Result.Content[0].Text, "client declined the approval request") || !strings.Contains(response.Result.Content[0].Text, "effective session policy") {
		t.Fatalf("nested approval refusal not reported as an error: %s", out.String())
	}
}

func TestNestedApprovalFailuresRemainVisibleAndReplayable(t *testing.T) {
	children := []ChildRun{{Alias: "child", ApprovalFailures: []string{"child refused"}, Children: []ChildRun{{Alias: "grandchild", ApprovalFailures: []string{"grandchild refused"}}}}}
	text := childrenText(children, "  ")
	for _, want := range []string{"child refused", "grandchild refused"} {
		if !strings.Contains(text, want) {
			t.Fatalf("child output dropped %q: %s", want, text)
		}
	}
	failures := allApprovalFailures([]string{"parent refused"}, children)
	b, err := json.Marshal(storedResult{ApprovalFailures: failures})
	if err != nil {
		t.Fatal(err)
	}
	var restored storedResult
	if err := json.Unmarshal(b, &restored); err != nil {
		t.Fatal(err)
	}
	if len(restored.ApprovalFailures) != 3 || restored.ApprovalFailures[2] != "grandchild refused" {
		t.Fatalf("replayed failures = %v", restored.ApprovalFailures)
	}
}

func TestExpiredChoiceCancelsClientRequest(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	s := &server{out: writer, pending: map[int]chan rpcMessage{}}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan bool, 1)
	go func() {
		_, ok := s.choose(Pick{Primitive: "test", Capability: "x", Servers: []string{"a", "b"}, ctx: ctx})
		done <- ok
	}()
	scanner := bufio.NewScanner(reader)
	if !scanner.Scan() {
		t.Fatal("choice request was not emitted")
	}
	var request struct {
		ID int `json:"id"`
	}
	if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
		t.Fatal(err)
	}
	cancel()
	if !scanner.Scan() {
		t.Fatal("cancellation was not emitted")
	}
	var notice struct {
		Method string `json:"method"`
		Params struct {
			RequestID int `json:"requestId"`
		} `json:"params"`
	}
	if err := json.Unmarshal(scanner.Bytes(), &notice); err != nil {
		t.Fatal(err)
	}
	if notice.Method != "notifications/cancelled" || notice.Params.RequestID != request.ID || <-done {
		t.Fatalf("choice cancellation = %+v", notice)
	}
	if len(s.pending) != 0 {
		t.Fatalf("pending choice retained after cancellation: %d", len(s.pending))
	}
}

func TestParentRequestCancellationCancelsPrompt(t *testing.T) {
	reader, writer := io.Pipe()
	defer reader.Close()
	defer writer.Close()
	ctx, cancel := context.WithCancel(context.Background())
	s := &server{out: writer, pending: map[int]chan rpcMessage{}, requestCtx: ctx}
	done := make(chan Grant, 1)
	go func() { done <- s.elicit(Ask{Primitive: "test", Kind: "write", Effect: "write"}) }()
	scanner := bufio.NewScanner(reader)
	if !scanner.Scan() {
		t.Fatal("approval request was not emitted")
	}
	cancel()
	if !scanner.Scan() {
		t.Fatal("cancellation was not emitted")
	}
	var notification struct {
		Method string `json:"method"`
	}
	if err := json.Unmarshal(scanner.Bytes(), &notification); err != nil {
		t.Fatal(err)
	}
	if notification.Method != "notifications/cancelled" || (<-done).OK {
		t.Fatalf("cancellation = %+v", notification)
	}
}

func TestLegacyChildDoesNotPretendApprovalEvidenceExists(t *testing.T) {
	if got := (storedResult{}).recoveredApprovalFailures(); len(got) != 1 || !strings.Contains(got[0], "does not retain approval evidence") {
		t.Fatalf("legacy evidence = %v", got)
	}
	if got := (storedResult{ApprovalEvidence: true}).recoveredApprovalFailures(); len(got) != 0 {
		t.Fatalf("complete evidence = %v", got)
	}
}

func TestAcceptedElicitationHonorsApprovalLimit(t *testing.T) {
	for _, tc := range []struct {
		result string
		want   int
	}{
		{`{"action":"accept","content":{"approve":true}}`, 1},
		{`{"action":"accept","content":{"approve":true,"limit":3}}`, 3},
	} {
		reader, writer := io.Pipe()
		s := &server{out: writer, pending: map[int]chan rpcMessage{}}
		done := make(chan Grant, 1)
		go func() { done <- s.elicit(Ask{Primitive: "test", Kind: "write", Effect: "write"}) }()
		scanner := bufio.NewScanner(reader)
		if !scanner.Scan() {
			t.Fatal("approval request was not emitted")
		}
		var request struct {
			ID int `json:"id"`
		}
		if err := json.Unmarshal(scanner.Bytes(), &request); err != nil {
			t.Fatal(err)
		}
		id, _ := json.Marshal(request.ID)
		raw := json.RawMessage(id)
		s.deliver(rpcMessage{ID: &raw, Result: json.RawMessage(tc.result)})
		if grant := <-done; !grant.OK || grant.Limit != tc.want {
			t.Fatalf("accepted grant = %+v, want limit %d", grant, tc.want)
		}
		reader.Close()
		writer.Close()
	}
}
