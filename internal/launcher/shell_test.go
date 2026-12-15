package launcher

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestShellInitIdempotentAndLiteral(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "space ' and $(not-run)")
	script, err := ShellInit("sh", directory)
	if err != nil {
		t.Fatal(err)
	}
	command := exec.Command("sh", "-c", script+script+"printf '%s' \"$PATH\"")
	command.Env = append(os.Environ(), "PATH=/usr/bin:/bin")
	output, err := command.Output()
	if err != nil {
		t.Fatal(err)
	}
	expected := directory + ":/usr/bin:/bin"
	if string(output) != expected {
		t.Fatalf("%q != %q", output, expected)
	}
}
func TestShellInitRejectsUnsupportedInputs(t *testing.T) {
	for _, directory := range []string{"relative", "/tmp/new\nline", "/tmp/colon:path"} {
		if _, err := ShellInit("sh", directory); err == nil {
			t.Fatal(directory)
		}
	}
	if _, err := ShellInit("unsupported-shell", "/tmp/shims"); err == nil {
		t.Fatal("unsupported syntax accepted")
	}
	script, _ := ShellInit("zsh", "/tmp/shims")
	if !strings.Contains(script, "hash -r") {
		t.Fatal("shell command cache not refreshed")
	}
}

func TestShellInitPromotesExistingShimWithoutChangingOtherEntries(t *testing.T) {
	directory := "/tmp/fennec shims"
	for _, shell := range []string{"sh", "bash", "zsh"} {
		binary, err := exec.LookPath(shell)
		if err != nil {
			continue
		}
		t.Run(shell, func(t *testing.T) {
			home := t.TempDir()
			script, err := ShellInit(shell, directory)
			if err != nil {
				t.Fatal(err)
			}
			command := exec.Command(binary, "-c", script+script+"printf '%s' \"$PATH\"")
			command.Env = append(os.Environ(), "HOME="+home, "ZDOTDIR="+home, "BASH_ENV=", "ENV=", "PATH=/usr/bin::"+directory+":/bin:"+directory+":")
			output, err := command.Output()
			if err != nil {
				t.Fatal(err)
			}
			if string(output) != directory+":/usr/bin::/bin:" {
				t.Fatalf("path ordering/empty entries changed: %q", output)
			}
		})
	}
}

func TestShellInitSkipsReorderWhenAlreadyFirst(t *testing.T) {
	directory := "/tmp/fennec shims"
	for _, shell := range []string{"sh", "bash"} {
		binary, err := exec.LookPath(shell)
		if err != nil {
			continue
		}
		t.Run(shell, func(t *testing.T) {
			script, err := ShellInit(shell, directory)
			if err != nil {
				t.Fatal(err)
			}
			probe := "hash() { printf 'HASH_CALLED\\n'; }\n" + script + "printf 'PATH=%s' \"$PATH\""
			// Already first with no duplicates: no reorder and no hash -r.
			cmd := exec.Command(binary, "-c", probe)
			cmd.Env = []string{"PATH=" + directory + ":/usr/bin:/bin"}
			out, err := cmd.Output()
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(out), "HASH_CALLED") || string(out) != "PATH="+directory+":/usr/bin:/bin" {
				t.Fatalf("reordered when already first: %q", out)
			}
			// Not first or duplicated: reorders and refreshes hash.
			for _, initial := range []string{"/usr/bin:" + directory + ":/bin", directory + ":/usr/bin:" + directory + ":/bin"} {
				cmd = exec.Command(binary, "-c", probe)
				cmd.Env = []string{"PATH=" + initial}
				out, err = cmd.Output()
				if err != nil {
					t.Fatal(err)
				}
				if !strings.Contains(string(out), "HASH_CALLED\n") || !strings.HasSuffix(string(out), "PATH="+directory+":/usr/bin:/bin") {
					t.Fatalf("did not reorder %q: %q", initial, out)
				}
			}
		})
	}
	fishScript, err := ShellInit("fish", directory)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(fishScript, `if set -q PATH[1]; and test "$PATH[1]" = "$fennec_shim_path"`) {
		t.Fatalf("fish ShellInit missing already-first guard:\n%s", fishScript)
	}
}
