package cli

import (
	"strings"
	"testing"
)

func TestHelpListsCloudAndVersionOnce(t *testing.T) {
	for _, want := range []string{"fen --version", "fen uninstall", "fen cloud status", "fen cloud byoc", "deploy <[user@]server>"} {
		if !strings.Contains(fenControlHelp, want) {
			t.Errorf("fen --help does not mention %q", want)
		}
	}
	if n := strings.Count(fenControlHelp, "Picker:"); n != 1 {
		t.Errorf("the Picker line is printed %d times", n)
	}
	for _, line := range strings.Split(fenControlHelp, "\n") {
		if strings.HasPrefix(line, "\t") {
			t.Errorf("help line indented with a tab: %q", line)
		}
	}
}
