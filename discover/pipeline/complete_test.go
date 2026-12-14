package pipeline

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/Telara-Labs/TAP-Runtime/discover/trace"
)

type completeReader struct {
	sessions []trace.Session
	err      error
}

func (r completeReader) Client() string                          { return "test" }
func (r completeReader) Read(time.Time) ([]trace.Session, error) { return r.sessions, r.err }
func (r completeReader) ReadBounded(time.Time, int64) ([]trace.Session, error) {
	return r.sessions, r.err
}

func TestCompletePatternsPreservesSessionsAndRefusesIncomplete(t *testing.T) {
	var sessions []trace.Session
	for i := 0; i < 3; i++ {
		s := trace.Session{ID: fmt.Sprint(i), Client: "same-client"}
		for j := 0; j < 6; j++ {
			s.Calls = append(s.Calls, trace.Call{ID: fmt.Sprintf("%d-%d", i, j), Tool: fmt.Sprintf("mcp:tool%d", j), Time: time.Unix(int64(j), 0)})
		}
		sessions = append(sessions, s)
	}
	o := DefaultOptions()
	o.Readers = []trace.Reader{completeReader{sessions: sessions}}
	o.Patterns, o.CompletePatternBudget = true, 64<<20
	rep, err := Run(o)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Candidates) == 0 || len(rep.Candidates[0].Steps) != 6 || rep.Candidates[0].Sessions != 3 {
		t.Fatalf("incomplete result: %+v", rep.Candidates)
	}
	for i, s := range rep.Corpus {
		if s.ID != sessions[i].ID || s.Client != sessions[i].Client {
			t.Fatalf("session order changed at %d", i)
		}
		for j, st := range s.Steps {
			if st.Call != j || st.Label != sessions[i].Calls[j].Tool {
				t.Fatalf("call order changed at %d/%d", i, j)
			}
		}
	}
	o.Readers = []trace.Reader{completeReader{sessions: sessions, err: errors.New("read failed")}}
	if rep, err := Run(o); err == nil || rep != nil {
		t.Fatalf("reader failure yielded %v, %v", rep, err)
	}
	sessions[1].ID = sessions[0].ID
	o.Readers = []trace.Reader{completeReader{sessions: sessions}}
	if rep, err := Run(o); err == nil || rep != nil {
		t.Fatalf("duplicate yielded %v, %v", rep, err)
	}
	sessions[1].ID = "1"
	sessions[1].Skipped = 1
	if rep, err := Run(o); err == nil || !strings.Contains(err.Error(), "incomplete") || rep != nil {
		t.Fatalf("skipped input yielded %v, %v", rep, err)
	}
	sessions[1].Skipped = 0
	o.CompletePatternBudget = 32768
	if rep, err := Run(o); err == nil || rep != nil {
		t.Fatalf("insufficient budget yielded %v, %v", rep, err)
	}
}

func TestCompleteBudgetRejectsOverflow(t *testing.T) {
	used := int64(1)
	if chargeCompleteBudget(&used, int64(^uint64(0)>>1), 8192, int(^uint(0)>>1), 1) || used != 1 {
		t.Fatal("overflow accepted")
	}
	if chargeCompleteBudget(&used, 100, 0, -1) {
		t.Fatal("negative length accepted")
	}
	if !chargeCompleteBudget(&used, 1000, 10, 2) || used != 523 {
		t.Fatalf("incorrect charge %d", used)
	}
}

func TestCompletePatternsIncludesUniformPath(t *testing.T) {
	var sessions []trace.Session
	for i := 0; i < 3; i++ {
		s := trace.Session{ID: fmt.Sprint(i), Client: "client"}
		for j := 0; j < 2; j++ {
			s.Calls = append(s.Calls, trace.Call{ID: fmt.Sprintf("%d-%d", i, j), Tool: "mcp:read", Args: map[string]string{"id": fmt.Sprint(j)}})
		}
		sessions = append(sessions, s)
	}
	o := DefaultOptions()
	o.Readers, o.Patterns, o.CompletePatternBudget = []trace.Reader{completeReader{sessions: sessions}}, true, 64<<20
	rep, err := Run(o)
	if err != nil {
		t.Fatal(err)
	}
	if len(rep.Candidates) == 0 || len(rep.Candidates[0].Steps) != 2 {
		t.Fatalf("uniform path missing: %+v", rep.Candidates)
	}
}

func TestCompletePatternsRefusesNormalizationLoss(t *testing.T) {
	s := trace.Session{ID: "s", Client: "client", Calls: []trace.Call{
		{ID: "one", Tool: "mcp:read", Args: map[string]string{"id": "same"}},
		{ID: "two", Tool: "mcp:read", Args: map[string]string{"id": "same"}},
	}}
	o := DefaultOptions()
	o.Readers, o.Patterns, o.CompletePatternBudget = []trace.Reader{completeReader{sessions: []trace.Session{s}}}, true, 64<<20
	if rep, err := Run(o); err == nil || rep != nil {
		t.Fatalf("normalization loss yielded %v, %v", rep, err)
	}
}
