package cli

import (
	"os"
	"path/filepath"
	"testing"
)

// The broker starts when a cloud computer is prepared; nothing goes into the
// shell startup files until an agent is taken over.
func TestTerminalIntegrationWaitsForTakeover(t *testing.T) {
	home := t.TempDir()
	if terminalIntegrationDue(home, nil) {
		t.Fatal("terminal integration installed before any agent was taken over")
	}
	if !terminalIntegrationDue(home, []string{"codex"}) {
		t.Fatal("terminal integration not installed for a taken-over agent")
	}
	shims := filepath.Join(home, ".local/share/fennec/shims")
	if err := os.MkdirAll(shims, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(shims, "codex"), nil, 0o700); err != nil {
		t.Fatal(err)
	}
	if !terminalIntegrationDue(home, nil) {
		t.Fatal("an installed terminal integration is no longer kept current")
	}
}
