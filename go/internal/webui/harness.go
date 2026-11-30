package webui

import (
	"fmt"
	"strings"
)

// The agent harnesses the UI knows. Harnesses are configuration: the one place that compares these names is
// HarnessOf, and the one place that checks a configured name is ParseHarnesses.
const (
	HarnessClaudeCode = "claude-code"
	HarnessCodex      = "codex"
	HarnessCursor     = "cursor"
	HarnessOther      = "other"
)

// HarnessesEnv is the environment variable that chooses the harnesses the UI offers (comma list).
const HarnessesEnv = "HIVEMILL_UI_HARNESSES"

var supportedHarnesses = []string{HarnessClaudeCode, HarnessCodex, HarnessCursor}

// DefaultHarnesses is what the UI offers when HIVEMILL_UI_HARNESSES is not set.
func DefaultHarnesses() []string { return []string{HarnessClaudeCode, HarnessCodex} }

// ParseHarnesses reads the comma list of HIVEMILL_UI_HARNESSES. An empty value is the default; a name that is not
// supported is an error naming it, so a typo never hides a harness silently.
func ParseHarnesses(v string) ([]string, error) {
	if strings.TrimSpace(v) == "" {
		return DefaultHarnesses(), nil
	}
	var out []string
	seen := map[string]bool{}
	for _, name := range strings.Split(v, ",") {
		name = strings.TrimSpace(name)
		if name == "" {
			continue
		}
		ok := false
		for _, s := range supportedHarnesses {
			ok = ok || s == name
		}
		if !ok {
			return nil, fmt.Errorf("%s: unknown harness %q (supported: %s)", HarnessesEnv, name, strings.Join(supportedHarnesses, ", "))
		}
		if !seen[name] {
			seen[name] = true
			out = append(out, name)
		}
	}
	if len(out) == 0 {
		return DefaultHarnesses(), nil
	}
	return out, nil
}

// HarnessOf derives the harness of a session from hm_sessions.agent and hm_sessions.model, and of a legacy goal
// row from goals.org (pass it as org with an empty agent and model). The agent wins over the model, the model over
// the org; a name that matches nothing is "other". Matching is by prefix on the lower-cased value.
func HarnessOf(agent, model, org string) string {
	for _, v := range []string{agent, model, org} {
		v = strings.ToLower(strings.TrimSpace(v))
		switch {
		case v == "":
			continue
		case strings.HasPrefix(v, "claude"):
			return HarnessClaudeCode
		case strings.HasPrefix(v, "codex"):
			return HarnessCodex
		case strings.HasPrefix(v, "cursor"):
			return HarnessCursor
		}
	}
	return HarnessOther
}
