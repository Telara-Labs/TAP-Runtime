package main

import (
	"strings"
	"testing"
)

func TestSearchGuidanceIsSelective(t *testing.T) {
	desc, _ := searchTool["description"].(string)
	skill := strings.SplitN(authorSkill, "\n---", 2)[0]
	for name, text := range map[string]string{"server instructions": serverInstructions, "tap_search": desc, "tap-author description": skill} {
		if strings.Contains(text, "every request") {
			t.Errorf("%s still mandates a search for every request", name)
		}
		if !strings.Contains(text, "repeatable") || !strings.Contains(text, "simple lookups") {
			t.Errorf("%s must describe the repeatable-work boundary and simple lookup exclusion", name)
		}
	}
	if !strings.Contains(serverInstructions, "explicitly requests TAP") {
		t.Error("server instructions must preserve explicit requests for TAP")
	}
}
