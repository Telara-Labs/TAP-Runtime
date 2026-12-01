package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCodexApprovalPolicyIsReadFromItsConfig(t *testing.T) {
	cases := []struct {
		name, config, where, value string
	}{
		{"top level", "model = \"x\"\napproval_policy = \"never\"\n[mcp_servers.tap]\ncommand = \"tap\"\n", "its configuration", `"never"`},
		{"single quotes", "approval_policy = 'never' # no prompts\n", "its configuration", `"never"`},
		{"asks", "approval_policy = \"on-request\"\n", "its configuration", `"on-request"`},
		{"unset", "[mcp_servers.tap]\napproval_policy = \"never\"\n", "", ""},
		{"comment only", "# approval_policy = \"never\"\n", "", ""},
		{"active profile wins", "profile = \"work\"\napproval_policy = \"on-request\"\n[profiles.work]\napproval_policy = \"never\"\n", `the active profile "work"`, `"never"`},
		{"inactive profile ignored", "approval_policy = \"on-request\"\n[profiles.work]\napproval_policy = \"never\"\n", "its configuration", `"on-request"`},
		{"inline table", "approval_policy = { granular = { mcp_elicitations = false } }\n", "its configuration", "{ granular = { mcp_elicitations = false } }"},
		{"table", "[approval_policy.granular]\nmcp_elicitations = false\n", "its configuration", "table"},
	}
	for _, c := range cases {
		where, value := codexApprovalPolicy(c.config)
		if where != c.where || value != c.value {
			t.Errorf("%s: got (%q, %q), want (%q, %q)", c.name, where, value, c.where, c.value)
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
	if got := clientDeclinesPrompts("codex-mcp-client", home); !strings.Contains(got, `approval_policy = "never"`) || !strings.Contains(got, "on-request") {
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
