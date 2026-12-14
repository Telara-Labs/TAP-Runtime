package routine

import (
	"errors"

	"github.com/Telara-Labs/TAP-Runtime/discover/model"
)

// ErrIncompleteMining means the complete search cannot fit its working budget.
var ErrIncompleteMining = errors.New("complete pattern mining exceeds its working budget")

const boundedSteps = 20
const boundedSessions = 1024

type boundedPattern struct {
	items [boundedSteps]int
	n     int
}

// MineBounded enumerates all nonempty gapped patterns at the requested support.
// Its budget limits search accounting charges, not process memory.
func MineBounded(seqs [][]int, window, support int, budget int64) ([]model.Pattern, error) {
	if window < 1 || support < 1 || len(seqs) > boundedSessions || budget < 32768 {
		return nil, ErrIncompleteMining
	}
	for _, s := range seqs {
		if len(s) > boundedSteps {
			return nil, ErrIncompleteMining
		}
	}
	// Each retained pattern is charged for its fixed search record, output
	// items, the largest possible session set, and allocator overhead.
	capacity := int(min(budget/32768, 65536))
	patterns := make([]boundedPattern, 0, capacity)
	var path [boundedSteps]int
	visits := 0
	for _, seq := range seqs {
		var enumerate func(int, int) error
		enumerate = func(start, n int) error {
			end := len(seq)
			if n > 0 && end > start+window {
				end = start + window
			}
			for i := start; i < end; i++ {
				visits++
				if visits > 1_000_000 {
					return ErrIncompleteMining
				}
				path[n] = seq[i]
				length := n + 1
				found := false
				for j := range patterns {
					p := &patterns[j]
					if p.n != length {
						continue
					}
					equal := true
					for k := 0; k < length; k++ {
						if p.items[k] != path[k] {
							equal = false
							break
						}
					}
					if equal {
						found = true
						break
					}
				}
				if !found {
					if len(patterns) == capacity {
						return ErrIncompleteMining
					}
					p := boundedPattern{n: length}
					copy(p.items[:], path[:length])
					patterns = append(patterns, p)
				}
				if err := enumerate(i+1, length); err != nil {
					return err
				}
			}
			return nil
		}
		if err := enumerate(0, 0); err != nil {
			return nil, err
		}
	}
	out := make([]model.Pattern, 0, len(patterns))
	for _, p := range patterns {
		var scratch [boundedSessions]int
		count := 0
		for s, seq := range seqs {
			var prev, next [boundedSteps]bool
			for pos, x := range seq {
				prev[pos] = x == p.items[0]
			}
			for k := 1; k < p.n; k++ {
				next = [boundedSteps]bool{}
				for pos, x := range seq {
					if x != p.items[k] {
						continue
					}
					for before := max(0, pos-window); before < pos; before++ {
						if prev[before] {
							next[pos] = true
							break
						}
					}
				}
				prev = next
			}
			matched := false
			for pos := range seq {
				if prev[pos] {
					matched = true
					break
				}
			}
			if matched {
				scratch[count] = s
				count++
			}
		}
		if count >= support {
			items := append([]int(nil), p.items[:p.n]...)
			sessions := append([]int(nil), scratch[:count]...)
			out = append(out, model.Pattern{Items: items, Sessions: sessions})
		}
	}
	return out, nil
}
