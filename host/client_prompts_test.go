package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexPromptPolicyIsReadFromItsConfig(t *testing.T) {
	cases := []struct {
		name, config, where string
		state               promptState
	}{
		{"unset asks", "model = \"x\"\n[mcp_servers.tap]\ncommand = \"tap\"\n", "", promptsShown},
		{"never", "model = \"x\"\napproval_policy = \"never\"\n[mcp_servers.tap]\ncommand = \"tap\"\n", "its configuration", promptsDeclined},
		{"single quotes", "approval_policy = 'never' # no prompts\n", "its configuration", promptsDeclined},
		{"on-request", "approval_policy = \"on-request\"\n", "its configuration", promptsShown},
		{"untrusted", "approval_policy = \"untrusted\"\n", "its configuration", promptsShown},
		{"key in another table", "[mcp_servers.tap]\napproval_policy = \"never\"\n", "", promptsShown},
		{"comment only", "# approval_policy = \"never\"\n", "", promptsShown},
		{"active profile wins", "profile = \"work\"\napproval_policy = \"on-request\"\n[profiles.work]\napproval_policy = \"never\"\n", `the active profile "work"`, promptsDeclined},
		{"inactive profile ignored", "approval_policy = \"on-request\"\n[profiles.work]\napproval_policy = \"never\"\n", "its configuration", promptsShown},
		{"inline granular shows", "approval_policy = { granular = { rules = false, mcp_elicitations = true } }\n", "its configuration", promptsShown},
		{"inline granular declines", "approval_policy = { granular = { mcp_elicitations = false } }\n", "its configuration", promptsDeclined},
		{"inline granular silent", "approval_policy = { granular = { rules = false } }\n", "its configuration", promptsUnknown},
		{"table granular declines", "[approval_policy.granular]\nmcp_elicitations = false\n", "its configuration", promptsDeclined},
		{"table granular shows", "[approval_policy.granular]\nmcp_elicitations = true\n", "its configuration", promptsShown},
	}
	for _, c := range cases {
		where, state, _ := codexPromptPolicy(c.config)
		if where != c.where || state != c.state {
			t.Errorf("%s: got (%q, %d), want (%q, %d)", c.name, where, state, c.where, c.state)
		}
	}
}

func TestOnlyACodexConfigThatDeclinesPromptsGivesAHint(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", "")
	if got := clientDeclinesPrompts("codex-mcp-client", home); got != "" {
		t.Fatalf("no config gave a hint: %s", got)
	}
	writeHomeFile(t, home, ".codex/config.toml", "approval_policy = \"never\"\n")
	if got := clientDeclinesPrompts("codex-mcp-client", home); !strings.Contains(got, `approval_policy = "never"`) || !strings.Contains(got, "tap install --client codex") {
		t.Fatalf("hint does not name the setting and its fix: %s", got)
	}
	if got := clientDeclinesPrompts("claude-code", home); got != "" {
		t.Fatalf("another client was given Codex's hint: %s", got)
	}
	writeHomeFile(t, home, ".codex/config.toml", "approval_policy = \"untrusted\"\n")
	if got := clientDeclinesPrompts("codex-mcp-client", home); got != "" {
		t.Fatalf("a policy that asks gave a hint: %s", got)
	}
	alt := t.TempDir()
	os.WriteFile(filepath.Join(alt, "config.toml"), []byte("approval_policy = \"never\"\n"), 0o600)
	t.Setenv("CODEX_HOME", alt)
	if got := clientDeclinesPrompts("codex-mcp-client", home); !strings.Contains(got, alt) {
		t.Fatalf("CODEX_HOME was not read: %s", got)
	}
}

// Codex advertises elicitation, and under approval_policy = "never" it
// declines every prompt without showing it. The refusal names that setting,
// so the agent can tell the person what to change.
func TestARefusalUnderCodexNeverNamesTheSetting(t *testing.T) {
	dir := inDir(t)
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("CODEX_HOME", "")
	writeHomeFile(t, home, ".codex/config.toml", "approval_policy = \"never\"\n")
	old := testClientName
	testClientName = "codex-mcp-client"
	t.Cleanup(func() { testClientName = old })
	c := startServer(t, true, decline)
	pkg := writePackage(t, writeManifest, writeScript)
	trustTestPackage(t, pkg)
	out := c.run(pkg)
	if len(c.asked) == 0 {
		t.Fatal("the client was never asked")
	}
	if entries, _ := os.ReadDir(filepath.Join(dir, "out")); len(entries) != 0 {
		t.Fatal("a declined write ran")
	}
	if !strings.Contains(out, `approval_policy = "never"`) {
		t.Fatalf("the refusal does not name the Codex setting:\n%s", out)
	}

	writeHomeFile(t, home, ".codex/config.toml", "approval_policy = \"on-request\"\n")
	if out := c.run(pkg); strings.Contains(out, "approval_policy") {
		t.Fatalf("a person's no under a policy that asks was blamed on the policy:\n%s", out)
	}
}

// The runner sends form prompts. A client that declares only URL prompts
// (Claude Desktop 7.37) cannot show them and is treated as one that cannot
// ask; the 2025-06-18 empty capability still means forms.
func TestOnlyAClientThatDeclaresFormPromptsIsAsked(t *testing.T) {
	cases := map[string]bool{
		``:                     false,
		`{}`:                   true,
		`{"form":{}}`:          true,
		`{"form":{},"url":{}}`: true,
		`{"url":{}}`:           false,
		`null`:                 false,
		`"yes"`:                false,
	}
	for raw, want := range cases {
		if got := canShowForms([]byte(raw)); got != want {
			t.Errorf("%s: got %v, want %v", raw, got, want)
		}
	}
}
