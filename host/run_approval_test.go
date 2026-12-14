package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestApprovalBudgetSpendsByKindAndReportsCompletedCount(t *testing.T) {
	var journal bytes.Buffer
	var asks []Ask
	o := Options{Approve: func(a Ask) Grant {
		asks = append(asks, a)
		if len(asks) == 1 {
			return Grant{OK: true, Limit: 1}
		}
		return Grant{}
	}}
	budget := newApprovalBudget(o, nil, newRootTree(10, "example", "digest"), &journal)
	var approvedCalls int
	op := func(approved bool) reply {
		if !approved {
			return reply{Gated: true}
		}
		approvedCalls++
		return reply{Result: "done"}
	}

	if got := budget.run(op, "write files under out", "out/a.txt", "write", true); got.Gated || got.Result != "done" {
		t.Fatalf("first approved operation = %+v", got)
	}
	if got := budget.run(op, "write files under out", "out/b.txt", "write", true); !got.Gated {
		t.Fatalf("operation beyond the allowance should remain gated: %+v", got)
	}
	if approvedCalls != 1 {
		t.Fatalf("approved operation ran %d times, want exactly once", approvedCalls)
	}
	if len(asks) != 2 || asks[0].Done != 0 || asks[1].Done != 1 || asks[0].Primitive != "example" {
		t.Fatalf("approval requests = %+v", asks)
	}
	if got := journal.String(); strings.Count(got, `"outcome":"approved"`) != 1 || strings.Count(got, `"outcome":"not_approved"`) != 1 {
		t.Fatalf("approval journal did not record both decisions: %s", got)
	}
}

func TestApprovalFailureRemainsGatedAndExplainsWhy(t *testing.T) {
	var journal bytes.Buffer
	budget := newApprovalBudget(Options{Approve: func(Ask) Grant {
		return Grant{Reason: "the client returned an error to the approval request (code -32600)"}
	}}, nil, newRootTree(10, "example", "digest"), &journal)
	runs := 0
	r := budget.run(func(approved bool) reply {
		if approved {
			runs++
		}
		return reply{Refused: "write command needs approval", Gated: true}
	}, "run command", "run command", "write", true)
	if runs != 0 || !r.Gated || !strings.Contains(r.Refused, "code -32600") {
		t.Fatalf("approval failure lost or command ran: runs=%d reply=%+v", runs, r)
	}
	repeated := budget.run(func(bool) reply { return reply{Refused: "write command needs approval", Gated: true} }, "run command", "run command", "write", true)
	if !strings.Contains(repeated.Refused, "code -32600") {
		t.Fatalf("repeated refusal lost its reason: %+v", repeated)
	}
}

func TestConcurrentRefusalsAskOnceAndPreserveReason(t *testing.T) {
	var journal bytes.Buffer
	asks := 0
	budget := newApprovalBudget(Options{Approve: func(Ask) Grant {
		asks++
		return Grant{Reason: "client cancelled"}
	}}, nil, newRootTree(100, "example", "digest"), &journal)
	const count = 16
	results := make(chan reply, count)
	for i := 0; i < count; i++ {
		go func() {
			results <- budget.run(func(approved bool) reply {
				if approved {
					return reply{Result: "unexpected write"}
				}
				return reply{Refused: "write needs approval", Gated: true}
			}, "same operation", "same operation", "write", true)
		}()
	}
	for i := 0; i < count; i++ {
		r := <-results
		if !r.Gated || !strings.Contains(r.Refused, "client cancelled") {
			t.Fatalf("refusal = %+v", r)
		}
	}
	if asks != 1 {
		t.Fatalf("approval prompts = %d, want 1", asks)
	}
}
