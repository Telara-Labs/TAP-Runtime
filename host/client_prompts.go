package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// A client can advertise elicitation and still answer every prompt itself,
// without showing it to anyone. The runner cannot tell that answer from a
// person's no, so the refusal alone ("write tool needs approval") leaves the
// agent and the person with nothing to change. clientDeclinesPrompts reads
// the client's own configuration for a setting that makes it decline every
// prompt, and names that setting and its fix. "" means no such setting was
// found, which is not proof that a person saw the prompt.
func clientDeclinesPrompts(clientName, home string) string {
	if clientFor(clientName) != "codex" {
		return ""
	}
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".codex")
	}
	file := filepath.Join(dir, "config.toml")
	b, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	where, value := codexApprovalPolicy(string(b))
	switch {
	case value == "":
		return ""
	case value == `"never"`:
		return fmt.Sprintf("Codex declines every approval prompt without showing it, because %s sets approval_policy = \"never\" in %s. Set it to \"on-request\" (or run the thread in a mode that asks), start a new Codex thread, and run this again; a yes given in the chat does not reach the runner", where, file)
	case strings.HasPrefix(value, "{") || value == "table":
		return fmt.Sprintf("%s sets a custom approval_policy in %s; if that policy does not allow MCP elicitations, Codex declines every approval prompt without showing it. Allow them (or set approval_policy = \"on-request\"), start a new Codex thread, and run this again", where, file)
	}
	return ""
}

// codexApprovalPolicy finds the approval_policy Codex uses from the text of
// its config.toml: the active profile's (profile = "x" selects
// [profiles.x]) over the top-level one. It returns where the value was set
// and the value as written; a policy written as its own table is "table".
// Only what decides approval_policy is read; this is not a TOML parser.
func codexApprovalPolicy(text string) (where, value string) {
	table := ""
	profile := ""
	top, inProfile := "", map[string]string{}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(stripTOMLComment(raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			table = strings.TrimSpace(strings.Trim(line, "[]"))
			// [approval_policy.granular] or [profiles.x.approval_policy...]
			if table == "approval_policy" || strings.HasPrefix(table, "approval_policy.") {
				if top == "" {
					top = "table"
				}
			}
			if name, ok := strings.CutPrefix(table, "profiles."); ok {
				if p, rest, found := strings.Cut(name, ".approval_policy"); found && (rest == "" || strings.HasPrefix(rest, ".")) {
					if inProfile[unquoteTOMLKey(p)] == "" {
						inProfile[unquoteTOMLKey(p)] = "table"
					}
				}
			}
			continue
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key, val = strings.TrimSpace(key), strings.TrimSpace(val)
		switch {
		case table == "" && key == "profile":
			profile = strings.Trim(val, `"'`)
		case table == "" && key == "approval_policy":
			top = val
		case strings.HasPrefix(table, "profiles.") && key == "approval_policy":
			inProfile[unquoteTOMLKey(strings.TrimPrefix(table, "profiles."))] = val
		}
	}
	if profile != "" && inProfile[profile] != "" {
		return fmt.Sprintf("the active profile %q", profile), normalizeTOMLString(inProfile[profile])
	}
	if top != "" {
		return "its configuration", normalizeTOMLString(top)
	}
	return "", ""
}

// normalizeTOMLString writes a single-quoted TOML string with double quotes,
// so "never" and 'never' compare the same.
func normalizeTOMLString(v string) string {
	if len(v) >= 2 && v[0] == '\'' && v[len(v)-1] == '\'' {
		return `"` + v[1:len(v)-1] + `"`
	}
	return v
}

func unquoteTOMLKey(k string) string {
	return strings.Trim(strings.TrimSpace(k), `"'`)
}

// stripTOMLComment drops a # comment that is outside a quoted string.
func stripTOMLComment(line string) string {
	var quote byte
	for i := 0; i < len(line); i++ {
		c := line[i]
		switch {
		case quote != 0:
			if c == '\\' && quote == '"' {
				i++
			} else if c == quote {
				quote = 0
			}
		case c == '"' || c == '\'':
			quote = c
		case c == '#':
			return line[:i]
		}
	}
	return line
}

// promptHint is clientDeclinesPrompts for this server's client, as a sentence
// to append to a refusal; "" when there is nothing to add.
func (s *server) promptHint() string {
	s.mu.Lock()
	name := s.clientName
	s.mu.Unlock()
	home, _ := os.UserHomeDir()
	return clientDeclinesPrompts(name, home)
}
