package desktopactivity

import (
	"encoding/json"
	"testing"
)

func TestAgyAttachedSessionHasOneSidebarEntry(t *testing.T) {
	for _, tc := range []struct {
		name, agent, attached, cloudState, localApp string
		hidden                                      bool
	}{
		{"attached agy", "agy", "blank-sweetcorn", "live", "antigravity", true},
		{"unrelated session", "agy", "another-session", "live", "antigravity", false},
		{"finished cloud", "agy", "blank-sweetcorn", "finished", "antigravity", false},
		{"stale label on shell", "agy", "blank-sweetcorn", "live", "", false},
		{"attached codex", "codex", "blank-sweetcorn", "live", "codex", true},
		{"separate codex fork", "codex", "another-session", "live", "codex", false},
		{"different agent", "agy", "blank-sweetcorn", "live", "codex", false},
		{"claude unchanged", "claude", "blank-sweetcorn", "live", "claude-code", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			local := terminal("t1", "working")
			local.Status.App = tc.localApp
			local.Labels = map[string]string{"fennec.session": "desktop-123", "fennec.attached": tc.attached}
			cloud := terminal("cloud:t2", "working")
			cloud.Source, cloud.State, cloud.Status.App = "cloud", tc.cloudState, tc.agent
			cloud.Labels = map[string]string{"fennec.session": "blank-sweetcorn", "fennec.agent": tc.agent}
			out := Update(Input{Terminals: []Terminal{local, cloud}})
			raw, _ := json.Marshal(out.Terminals[local.Address])
			var presentation map[string]any
			_ = json.Unmarshal(raw, &presentation)
			hidden := presentation["session_duplicate_of"] == cloud.Address
			if hidden != tc.hidden {
				t.Fatalf("duplicate = %v, want %v: %s", hidden, tc.hidden, raw)
			}
			// Presentation filtering never drops the terminal or its attention state.
			if _, ok := out.Terminals[local.Address]; !ok {
				t.Fatal("local terminal removed")
			}
		})
	}
}
