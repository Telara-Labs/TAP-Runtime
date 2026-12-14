package routine

import (
	"errors"
	"testing"
)

func TestMineBoundedCompleteAndRefuses(t *testing.T) {
	seqs := [][]int{{1, 1, 2}, {1, 1, 2}, {1, 1, 2}}
	patterns, err := MineBounded(seqs, 2, 3, 1<<20)
	if err != nil {
		t.Fatal(err)
	}
	seenUniform, seenAll := false, false
	for _, p := range patterns {
		if len(p.Sessions) != 3 {
			t.Fatalf("support = %d", len(p.Sessions))
		}
		if len(p.Items) == 2 && p.Items[0] == 1 && p.Items[1] == 1 {
			seenUniform = true
		}
		if len(p.Items) == 3 && p.Items[0] == 1 && p.Items[1] == 1 && p.Items[2] == 2 {
			seenAll = true
		}
	}
	if !seenUniform || !seenAll {
		t.Fatalf("missing paths: %+v", patterns)
	}
	if got, err := MineBounded(seqs, 2, 3, 32768); !errors.Is(err, ErrIncompleteMining) || got != nil {
		t.Fatalf("budget returned %v, %v", got, err)
	}
	if got, err := MineBounded([][]int{make([]int, boundedSteps+1)}, 2, 3, 1<<20); !errors.Is(err, ErrIncompleteMining) || got != nil {
		t.Fatalf("long session returned %v, %v", got, err)
	}
}
