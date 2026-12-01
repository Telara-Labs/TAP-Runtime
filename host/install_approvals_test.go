package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	agents "github.com/Telara-Labs/TAP-Runtime/discover/client"
)

// tap install makes Codex show the runner's approval prompts, whatever form
// its declining policy takes, changes nothing else, and --remove puts the
// original back byte for byte.
func TestInstallLetsCodexShowTheRunnersPrompts(t *testing.T) {
	cases := []struct{ name, config string }{
		{"top-level never", "approval_policy = \"never\"\nmodel = \"x\"\nsandbox_mode = \"danger-full-access\"\n\n[mcp_servers.tap]\ncommand = \"/bin/tap\"\nargs = [\"serve\"]\n"},
		{"single-quoted never with comment", "model = \"x\"\napproval_policy = 'never' # quiet\n"},
		{"active profile never", "profile = \"auto\"\napproval_policy = \"on-request\"\n\n[profiles.auto]\nmodel = \"x\"\napproval_policy = \"never\"\n"},
		{"inline granular false", "approval_policy = { granular = { sandbox_approval = true, mcp_elicitations = false } }\n"},
		{"inline granular silent", "approval_policy = { granular = { sandbox_approval = true, rules = false } }\n"},
		{"table granular false", "model = \"x\"\n\n[approval_policy.granular]\nsandbox_approval = true\nmcp_elicitations = false\n"},
		{"table granular silent", "model = \"x\"\n\n[approval_policy.granular]\nsandbox_approval = true\n"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			home := t.TempDir()
			t.Setenv("CODEX_HOME", "")
			writeHomeFile(t, home, ".codex/config.toml", c.config)
			file := filepath.Join(home, ".codex", "config.toml")
			var out, errs bytes.Buffer
			if rc := setupCodexApprovals(home, false, false, &out, &errs); rc != 0 {
				t.Fatalf("rc %d: %s%s", rc, out.String(), errs.String())
			}
			changed, _ := os.ReadFile(file)
			if _, state, v := codexPromptPolicy(string(changed)); state != promptsShown {
				t.Fatalf("Codex still does not show prompts (%s):\n%s", v, changed)
			}
			if !strings.Contains(out.String(), "Start a new Codex thread") {
				t.Errorf("the person was not told what changed: %s", out.String())
			}
			if b, _ := os.ReadFile(file + ".tap-backup"); string(b) != c.config {
				t.Errorf("no backup of the original")
			}
			// Everything but the policy is as it was.
			for _, l := range strings.Split(c.config, "\n") {
				if l != "" && !strings.Contains(l, "approval_policy") && !strings.Contains(l, "mcp_elicitations") && !strings.Contains(string(changed), l) {
					t.Errorf("line %q was lost:\n%s", l, changed)
				}
			}
			// Running it again changes nothing.
			out.Reset()
			setupCodexApprovals(home, false, false, &out, &errs)
			if again, _ := os.ReadFile(file); string(again) != string(changed) {
				t.Fatalf("a second install changed the file again:\n%s", again)
			}
			out.Reset()
			if rc := setupCodexApprovals(home, false, true, &out, &errs); rc != 0 {
				t.Fatalf("remove rc %d: %s", rc, errs.String())
			}
			if restored, _ := os.ReadFile(file); string(restored) != c.config {
				t.Fatalf("remove did not restore the original:\n%s\nwant:\n%s", restored, c.config)
			}
		})
	}
}

// The replacement for "never" keeps every other category rejected.
func TestCodexNeverBecomesGranularWithOnlyElicitationsShown(t *testing.T) {
	out, err := allowCodexElicitations("approval_policy = \"never\"\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"sandbox_approval = false", "rules = false", "skill_approval = false", "request_permissions = false", "mcp_elicitations = true"} {
		if !strings.Contains(out, want) {
			t.Errorf("missing %q:\n%s", want, out)
		}
	}
}

func TestInstallLeavesACodexThatAlreadyAsksAlone(t *testing.T) {
	for _, cfg := range []string{"approval_policy = \"on-request\"\n", "model = \"x\"\n", "approval_policy = { granular = { mcp_elicitations = true } }\n"} {
		home := t.TempDir()
		t.Setenv("CODEX_HOME", "")
		writeHomeFile(t, home, ".codex/config.toml", cfg)
		var out, errs bytes.Buffer
		if rc := setupCodexApprovals(home, false, false, &out, &errs); rc != 0 || !strings.Contains(out.String(), "shows the runner's approval prompts") {
			t.Fatalf("rc %d: %s%s", rc, out.String(), errs.String())
		}
		if b, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml")); string(b) != cfg {
			t.Fatalf("a policy that asks was changed:\n%s", b)
		}
	}
}

func TestInstallRefusesLoudlyWhatItCannotChangeInCodex(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", "")
	writeHomeFile(t, home, ".codex/config.toml", "approval_policy = \"never\"\n")
	writeHomeFile(t, home, ".codex/requirements.toml", "allowed_approval_policies = [\"never\", \"on-request\"]\n")
	var out, errs bytes.Buffer
	if rc := setupCodexApprovals(home, false, false, &out, &errs); rc == 0 || !strings.Contains(errs.String(), "requirements.toml") {
		t.Fatalf("a forbidden granular policy was not refused: rc %d %s", rc, errs.String())
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml")); string(b) != "approval_policy = \"never\"\n" {
		t.Fatalf("config changed against requirements.toml:\n%s", b)
	}

	home = t.TempDir()
	writeHomeFile(t, home, ".codex/config.toml", "approval_policy = \"sometimes\"\n")
	out.Reset()
	errs.Reset()
	if rc := setupCodexApprovals(home, false, false, &out, &errs); rc == 0 || errs.Len() == 0 {
		t.Fatalf("an unknown policy passed silently: rc %d %s", rc, out.String())
	}
}

func TestPrintChangesNothingInCodex(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", "")
	writeHomeFile(t, home, ".codex/config.toml", "approval_policy = \"never\"\n")
	var out, errs bytes.Buffer
	setupCodexApprovals(home, true, false, &out, &errs)
	if !strings.Contains(out.String(), "change in") {
		t.Fatalf("print did not say what would change: %s", out.String())
	}
	if b, _ := os.ReadFile(filepath.Join(home, ".codex", "config.toml")); string(b) != "approval_policy = \"never\"\n" {
		t.Fatalf("print changed the file")
	}
}

// Every agent install can connect gets a line saying how the runner's
// approval reaches the person there; none is passed over.
func TestEveryAgentGetsAnApprovalLine(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", "")
	for _, c := range agents.All() {
		if !agents.HasMCP(c) {
			continue
		}
		var out, errs bytes.Buffer
		if rc := setupApprovals(c, home, false, false, &out, &errs); rc != 0 {
			t.Errorf("%s: rc %d %s", c.ID, rc, errs.String())
		}
		if !strings.HasPrefix(out.String(), c.Name+":") {
			t.Errorf("%s: no approval line: %q", c.ID, out.String())
		}
		if c.ID != "codex" && approvalRoute(c.ID) == "" {
			t.Errorf("%s: install connects it but says nothing specific about its approvals", c.ID)
		}
	}
}
