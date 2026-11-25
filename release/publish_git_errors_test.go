package main

import (
	"fmt"
	"strings"
	"testing"
)

// A failed remote tag lookup must not be read as "no tag on that remote".
// With the error dropped, the version agreement check would pass on a partial
// view of the remotes and the release would continue as if nothing was there.
func TestPublishFailsWhenRemoteTagLookupFails(t *testing.T) {
	dir := releaseRepo(t)
	f := &fakeHosts{releases: map[string]int{}, npm: map[string]bool{}}
	base := f.run(dir)
	p := publisher(dir, f, "0.1.4", true)
	p.Run = func(name string, args ...string) (string, error) {
		if name == "git" && len(args) > 0 && args[0] == "ls-remote" {
			return "", fmt.Errorf("simulated ls-remote failure")
		}
		return base(name, args...)
	}
	r := p.Publish()
	if r.Status != "failed" || !strings.Contains(r.Reason, "ls-remote") {
		t.Fatalf("a failed remote tag lookup must fail the run: %+v", r)
	}
}

// A failed ahead-commit lookup must not be read as "nothing to push". With
// the error dropped, the run would skip the push and a --plan would publish
// an empty list of commits.
func TestPublishFailsWhenAheadCommitLookupFails(t *testing.T) {
	dir := releaseRepo(t)
	f := &fakeHosts{releases: map[string]int{}, npm: map[string]bool{}}
	base := f.run(dir)
	p := publisher(dir, f, "0.1.4", true)
	p.Run = func(name string, args ...string) (string, error) {
		if name == "git" && len(args) > 0 && args[0] == "log" {
			return "", fmt.Errorf("simulated git log failure")
		}
		return base(name, args...)
	}
	r := p.Publish()
	if r.Status != "failed" || !strings.Contains(r.Reason, "push origin") || !strings.Contains(r.Reason, "git log") {
		t.Fatalf("a failed ahead-commit lookup must fail the run: %+v", r)
	}
}
