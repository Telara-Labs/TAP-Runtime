package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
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
	file := codexConfigPath(home)
	b, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	where, state, value := codexPromptPolicy(string(b))
	switch state {
	case promptsDeclined:
		return fmt.Sprintf("Codex declines every approval prompt without showing it, because %s sets approval_policy = %s in %s. Run `tap install --client codex` (it keeps everything else as it is and lets Codex show these prompts) or set approval_policy = \"on-request\", start a new Codex thread, and run this again; a yes given in the chat does not reach the runner", where, value, file)
	case promptsUnknown:
		return fmt.Sprintf("%s sets approval_policy = %s in %s, which does not say whether MCP elicitations are shown; if they are not, Codex declines every approval prompt without showing it. Run `tap install --client codex` to allow them, start a new Codex thread, and run this again", where, value, file)
	}
	return ""
}

// canShowForms reports whether a client's elicitation capability covers the
// form prompts the runner sends (a requestedSchema). Since MCP 2025-11-25 the
// capability names its modes: {"form": {}} and/or {"url": {}}. An empty object
// is the 2025-06-18 form, which meant form prompts. A client that declares
// only "url" (Claude Desktop 7.37 does) cannot show the runner's question, so
// it is treated as a client that cannot ask: never sent a form it would
// reject, and every change refused with that reason.
func canShowForms(raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" {
		return false
	}
	var modes map[string]json.RawMessage
	if json.Unmarshal(raw, &modes) != nil {
		return false
	}
	if len(modes) == 0 {
		return true
	}
	_, form := modes["form"]
	return form
}

// codexConfigPath is the config.toml Codex reads: $CODEX_HOME, else ~/.codex.
func codexConfigPath(home string) string {
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		dir = filepath.Join(home, ".codex")
	}
	return filepath.Join(dir, "config.toml")
}

type promptState int

const (
	promptsShown    promptState = iota // unset (Codex's default asks), or a policy that asks
	promptsDeclined                    // "never", or granular with mcp_elicitations = false
	promptsUnknown                     // granular without mcp_elicitations, or a value not understood
)

var mcpElicitationsRe = regexp.MustCompile(`mcp_elicitations\s*=\s*(true|false)`)

// codexPromptPolicy decides, from the text of Codex's config.toml, whether
// Codex shows MCP elicitations: the active profile's approval_policy
// (profile = "x" selects [profiles.x]) over the top-level one. It returns
// where the deciding value was set and the value as written. Only what
// decides approval_policy is read; this is not a TOML parser.
func codexPromptPolicy(text string) (where string, state promptState, value string) {
	type policy struct {
		value       string // as written; "" when only a table form was seen
		table       bool   // [approval_policy.granular] form
		elicitation string // "true", "false" or "" from the table form
	}
	table, profile := "", ""
	top := policy{}
	profiles := map[string]*policy{}
	at := func(t string) (*policy, string, bool) {
		// The policy a table belongs to, and the rest of its name.
		if t == "approval_policy" || strings.HasPrefix(t, "approval_policy.") {
			return &top, strings.TrimPrefix(strings.TrimPrefix(t, "approval_policy"), "."), true
		}
		if name, ok := strings.CutPrefix(t, "profiles."); ok {
			if p, rest, found := strings.Cut(name, ".approval_policy"); found && (rest == "" || strings.HasPrefix(rest, ".")) {
				key := unquoteTOMLKey(p)
				if profiles[key] == nil {
					profiles[key] = &policy{}
				}
				return profiles[key], strings.TrimPrefix(rest, "."), true
			}
		}
		return nil, "", false
	}
	for _, raw := range strings.Split(text, "\n") {
		line := strings.TrimSpace(stripTOMLComment(raw))
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "[") {
			table = strings.TrimSpace(strings.Trim(line, "[]"))
			if p, _, ok := at(table); ok {
				p.table = true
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
			top.value = normalizeTOMLString(val)
		case strings.HasPrefix(table, "profiles.") && key == "approval_policy":
			name := unquoteTOMLKey(strings.TrimPrefix(table, "profiles."))
			if profiles[name] == nil {
				profiles[name] = &policy{}
			}
			profiles[name].value = normalizeTOMLString(val)
		default:
			if p, rest, ok := at(table); ok && rest == "granular" && key == "mcp_elicitations" {
				p.elicitation = val
			}
		}
	}
	decide := func(p policy) (promptState, string) {
		switch {
		case p.value == `"never"`:
			return promptsDeclined, p.value
		case p.value == `"on-request"` || p.value == `"untrusted"` || p.value == `"on-failure"`:
			return promptsShown, p.value
		case strings.HasPrefix(p.value, "{"):
			if m := mcpElicitationsRe.FindStringSubmatch(p.value); m != nil {
				if m[1] == "true" {
					return promptsShown, p.value
				}
				return promptsDeclined, p.value
			}
			return promptsUnknown, p.value
		case p.table:
			v := "a granular table"
			switch p.elicitation {
			case "true":
				return promptsShown, v
			case "false":
				return promptsDeclined, v + " with mcp_elicitations = false"
			}
			return promptsUnknown, v
		}
		return promptsUnknown, p.value
	}
	if p := profiles[profile]; profile != "" && p != nil && (p.value != "" || p.table) {
		s, v := decide(*p)
		return fmt.Sprintf("the active profile %q", profile), s, v
	}
	if top.value != "" || top.table {
		s, v := decide(top)
		return "its configuration", s, v
	}
	return "", promptsShown, ""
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
