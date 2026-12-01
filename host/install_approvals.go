package main

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	agents "github.com/Telara-Labs/TAP-Runtime/discover/client"
)

// The runner asks the person before a change through an MCP elicitation
// (serve.go). An install that connects the runner to an agent that then
// declines every elicitation unseen has connected a runner that can change
// nothing, and nobody is told. setupApprovals is the install step that makes
// the runner's prompts reach the person in each agent, or states for that
// agent how they reach the person and what is refused where they cannot. No
// agent is passed over without a line.
func setupApprovals(c agents.Client, home string, print, remove bool, stdout, stderr io.Writer) int {
	if c.ID == "codex" {
		return setupCodexApprovals(home, print, remove, stdout, stderr)
	}
	if remove || print {
		return 0
	}
	how := approvalRoute(c.ID)
	if how == "" {
		// An agent added to the registry without an entry here: say so
		// rather than claim anything about it.
		how = "how this agent handles the runner's approval prompts is not recorded; a change it does not show a prompt for is refused, and the refusal says why."
	}
	fmt.Fprintf(stdout, "%s: %s\n", c.Name, how)
	return 0
}

// approvalRoute says how the runner's approval reaches the person in an agent
// with no setting that declines it. Each line states what docs/install.md
// records for that agent.
func approvalRoute(id string) string {
	switch id {
	case "claude-code":
		return "approval prompts appear in Claude Code's own window; under claude -p nothing can be asked, so changes are refused there."
	case "copilot-cli":
		return "approval prompts appear as forms in Copilot CLI's terminal; under copilot -p it declines every form, so changes are refused there."
	case "goose":
		return "approval prompts appear as Yes/No questions in goose session; goose run cannot ask, so only what auto mode allows runs there."
	case "vscode-copilot":
		return "approval prompts appear in VS Code, inline in the chat or as a notification."
	case "gemini-cli":
		return "Gemini CLI cannot show the runner's prompts; its own tool confirmation (the hook installed above) asks the person instead."
	case "cursor", "cursor-cli":
		// Cursor 3.32 and cursor-agent 2026.10.22 declare elicitation {form}.
		return "approval prompts appear in Cursor (it declares MCP form prompts)."
	case "opencode":
		// OpenCode 2.4.1 declares elicitation {form, url}.
		return "OpenCode 2.4 and later declare MCP form prompts, so approval prompts appear there; an older OpenCode cannot show them, and there only reads run unasked and every change is refused."
	case "windsurf":
		return "whether Windsurf shows MCP form prompts is decided by what it declares when it connects: if it does, approval prompts appear there; if not, only reads run and each refused change says the agent cannot show a prompt."
	case "kilo", "crush":
		// Kilo 7.8.3 and Crush 0.97.1 declare no elicitation.
		return "it cannot show the runner's approval prompts, so a primitive that only reads runs where the agent itself would read unasked, and every change is refused."
	}
	return ""
}

// tapPolicyNote marks a Codex approval_policy line that tap install wrote,
// and keeps the line it replaced so --remove can put it back.
const tapPolicyNote = "# tap install: lets Codex show MCP approval prompts (the runner's); it replaced: "

var codexElicitationsFalse = regexp.MustCompile(`mcp_elicitations(\s*)=(\s*)false`)

// setupCodexApprovals lets Codex show MCP elicitations, changing nothing else.
// Under approval_policy = "never" Codex declines every elicitation without
// showing it. The granular policy with every category false except
// mcp_elicitations behaves as "never" for everything else (false rejects a
// category, true surfaces it) and shows the runner's prompts. A policy that
// already shows them is left alone, as is a config with none (Codex's default
// asks).
func setupCodexApprovals(home string, print, remove bool, stdout, stderr io.Writer) int {
	file := codexConfigPath(home)
	raw, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		if !remove && !print {
			fmt.Fprintf(stdout, "Codex: no %s, so Codex uses its default approval policy, which shows the runner's approval prompts.\n", file)
		}
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "Codex: cannot read %s, so whether it shows the runner's approval prompts is unknown: %v\n", file, err)
		return 1
	}
	text := string(raw)
	if remove {
		out, changed := restoreCodexPolicy(text)
		if !changed {
			return 0
		}
		if print {
			fmt.Fprintf(stdout, "restore in %s: the approval_policy line tap install replaced\n", file)
			return 0
		}
		if err := replaceConfigFile(file, []byte(out), 0o600); err != nil {
			fmt.Fprintf(stderr, "Codex: approval_policy not restored in %s: %v\n", file, err)
			return 1
		}
		fmt.Fprintf(stdout, "Codex: restored the approval_policy tap install replaced in %s.\n", file)
		return 0
	}
	where, state, value := codexPromptPolicy(text)
	if state == promptsShown {
		if !print {
			fmt.Fprintf(stdout, "Codex: shows the runner's approval prompts (%s).\n", describePolicy(where, value))
		}
		return 0
	}
	if why := codexForbidsGranular(home); why != "" {
		fmt.Fprintf(stderr, "Codex: %s sets approval_policy = %s, which declines the runner's approval prompts, and %s; every change will be refused in Codex until an administrator allows it\n", where, value, why)
		return 1
	}
	out, err := allowCodexElicitations(text)
	if err != nil {
		fmt.Fprintf(stderr, "Codex: %s sets approval_policy = %s in %s, which declines the runner's approval prompts, and %v; set approval_policy = \"on-request\" there\n", where, value, file, err)
		return 1
	}
	if print {
		fmt.Fprintf(stdout, "change in %s: approval_policy = %s becomes the granular policy that behaves the same except that it shows MCP approval prompts\n", file, value)
		return 0
	}
	if err := keepBackup(file, raw); err != nil {
		fmt.Fprintf(stderr, "Codex: approval_policy not changed: %v\n", err)
		return 1
	}
	if err := replaceConfigFile(file, []byte(out), 0o600); err != nil {
		fmt.Fprintf(stderr, "Codex: approval_policy not changed in %s: %v\n", file, err)
		return 1
	}
	fmt.Fprintf(stdout, "Codex: %s set approval_policy = %s, which declined the runner's approval prompts unseen; changed in %s so Codex shows them and does everything else as before. Start a new Codex thread to use it.\n", where, value, file)
	return 0
}

func describePolicy(where, value string) string {
	if value == "" {
		return "no approval_policy is set, and Codex's default asks"
	}
	return where + " sets approval_policy = " + value
}

// keepBackup writes the original once, as <file>.tap-backup, like the other
// configuration files install changes.
func keepBackup(file string, raw []byte) error {
	backup := file + ".tap-backup"
	if _, err := os.Stat(backup); err == nil {
		return nil
	}
	return os.WriteFile(backup, raw, 0o600)
}

const codexGranularNeverButElicitations = `{ granular = { sandbox_approval = false, rules = false, skill_approval = false, request_permissions = false, mcp_elicitations = true } }`

// allowCodexElicitations rewrites the approval_policy that decides Codex's
// behavior so it shows MCP elicitations. It finds the same line
// codexPromptPolicy decided by; a form it cannot rewrite is an error, never a
// silent no-op.
func allowCodexElicitations(text string) (string, error) {
	lines := strings.Split(text, "\n")
	idx, inTable := codexPolicyLine(lines)
	if idx < 0 {
		return "", fmt.Errorf("the line that sets it could not be found")
	}
	line := lines[idx]
	indent := line[:len(line)-len(strings.TrimLeft(line, " \t"))]
	note := indent + tapPolicyNote + strings.TrimSpace(line)
	var repl string
	switch {
	case inTable:
		// [approval_policy.granular] (or a profile's): mcp_elicitations = false.
		repl = codexElicitationsFalse.ReplaceAllString(line, "mcp_elicitations${1}=${2}true")
		if repl == line {
			// The table has no mcp_elicitations key: add it after the header.
			lines = append(lines[:idx+1], append([]string{note, indent + "mcp_elicitations = true"}, lines[idx+1:]...)...)
			return strings.Join(lines, "\n"), nil
		}
	default:
		key, val, _ := strings.Cut(stripTOMLComment(line), "=")
		val = normalizeTOMLString(strings.TrimSpace(val))
		switch {
		case val == `"never"`:
			repl = indent + strings.TrimSpace(key) + " = " + codexGranularNeverButElicitations
		case strings.HasPrefix(val, "{") && codexElicitationsFalse.MatchString(line):
			repl = codexElicitationsFalse.ReplaceAllString(line, "mcp_elicitations${1}=${2}true")
		case strings.HasPrefix(val, "{") && strings.Contains(val, "granular") && strings.Count(val, "}") >= 2:
			// granular = { ... } without the key: add it inside the inner table.
			at := strings.LastIndex(line, "}")
			inner := strings.LastIndex(line[:at], "}")
			body := strings.TrimSpace(line[strings.LastIndex(line[:inner], "{")+1 : inner])
			sep := ", "
			if body == "" {
				sep = " "
			}
			repl = strings.TrimRight(line[:inner], " ") + sep + "mcp_elicitations = true }" + line[inner+1:]
		default:
			return "", fmt.Errorf("its form (%s) is not one tap install can change", val)
		}
	}
	lines[idx] = repl
	lines = append(lines[:idx], append([]string{note}, lines[idx:]...)...)
	return strings.Join(lines, "\n"), nil
}

// codexPolicyLine is the index of the line that decides approval_policy, as
// codexPromptPolicy reads it: in the active profile when that profile sets
// one, else at the top level. inTable is set when the line is a table header
// or a key inside [..approval_policy.granular].
func codexPolicyLine(lines []string) (int, bool) {
	profile := ""
	for _, l := range lines {
		l = strings.TrimSpace(stripTOMLComment(l))
		if strings.HasPrefix(l, "[") {
			break
		}
		if k, v, ok := strings.Cut(l, "="); ok && strings.TrimSpace(k) == "profile" {
			profile = strings.Trim(strings.TrimSpace(v), `"'`)
		}
	}
	find := func(prefix string) (int, bool) {
		table := ""
		header := -1
		for i, raw := range lines {
			l := strings.TrimSpace(stripTOMLComment(raw))
			if strings.HasPrefix(l, "[") {
				table = strings.TrimSpace(strings.Trim(l, "[]"))
				if prefix == "" && table == "approval_policy.granular" ||
					prefix != "" && unquotedProfileTable(table) == prefix+".approval_policy.granular" {
					header = i
				}
				continue
			}
			k, _, ok := strings.Cut(l, "=")
			if !ok {
				continue
			}
			k = strings.TrimSpace(k)
			switch {
			case prefix == "" && table == "" && k == "approval_policy":
				return i, false
			case prefix != "" && unquotedProfileTable(table) == prefix && k == "approval_policy":
				return i, false
			case header >= 0 && k == "mcp_elicitations" &&
				(prefix == "" && table == "approval_policy.granular" || prefix != "" && unquotedProfileTable(table) == prefix+".approval_policy.granular"):
				return i, true
			}
		}
		if header >= 0 {
			return header, true
		}
		return -1, false
	}
	if profile != "" {
		if i, t := find("profiles." + profile); i >= 0 {
			return i, t
		}
	}
	return find("")
}

// unquotedProfileTable writes profiles."x".rest as profiles.x.rest.
func unquotedProfileTable(t string) string {
	return strings.NewReplacer(`"`, "", `'`, "").Replace(t)
}

// restoreCodexPolicy puts back the approval_policy line tap install replaced.
func restoreCodexPolicy(text string) (string, bool) {
	lines := strings.Split(text, "\n")
	for i, l := range lines {
		t := strings.TrimSpace(l)
		orig, ok := strings.CutPrefix(t, strings.TrimSpace(tapPolicyNote))
		if !ok || i+1 >= len(lines) {
			continue
		}
		orig = strings.TrimSpace(orig)
		indent := l[:len(l)-len(strings.TrimLeft(l, " \t"))]
		next := strings.TrimSpace(lines[i+1])
		if next == "mcp_elicitations = true" && strings.HasPrefix(orig, "[") {
			// The key was added under a table header: drop note and key.
			lines = append(lines[:i], lines[i+2:]...)
		} else {
			lines[i+1] = indent + orig
			lines = append(lines[:i], lines[i+1:]...)
		}
		return strings.Join(lines, "\n"), true
	}
	return text, false
}

// codexForbidsGranular reads Codex's requirements.toml, where an
// administrator may limit the approval policies a person can choose. It
// returns why the granular policy cannot be used, or "".
func codexForbidsGranular(home string) string {
	for _, file := range []string{"/etc/codex/requirements.toml", filepath.Join(filepath.Dir(codexConfigPath(home)), "requirements.toml")} {
		b, err := os.ReadFile(file)
		if err != nil {
			continue
		}
		for _, l := range strings.Split(string(b), "\n") {
			k, v, ok := strings.Cut(stripTOMLComment(l), "=")
			if !ok || strings.TrimSpace(k) != "allowed_approval_policies" {
				continue
			}
			if !strings.Contains(v, `"granular"`) && !strings.Contains(v, `'granular'`) {
				return fmt.Sprintf("%s allows only %s", file, strings.TrimSpace(v))
			}
		}
	}
	return ""
}
