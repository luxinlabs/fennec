package launcher

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// shellHome is a temporary home with a fake dispatcher that prints its
// arguments and a fake codex on a directory a version manager would own.
func shellHome(t *testing.T, shell string) (home, dispatcher, manager string) {
	t.Helper()
	if _, err := exec.LookPath(shell); err != nil {
		t.Skipf("%s not installed", shell)
	}
	home = t.TempDir()
	dispatcher = filepath.Join(home, "Library/Application Support/com.runta.fennec/bin/fen")
	if err := os.MkdirAll(filepath.Dir(dispatcher), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(dispatcher, []byte("#!/bin/sh\necho DISPATCHED \"$@\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	// The prompt hook treats a missing shims directory as a removed integration.
	if err := os.MkdirAll(filepath.Join(home, ".local/share/fennec/shims"), 0700); err != nil {
		t.Fatal(err)
	}
	manager = filepath.Join(home, ".local/share/mise/shims")
	if err := os.MkdirAll(manager, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(manager, "codex"), []byte("#!/bin/sh\necho MISE \"$@\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	return home, dispatcher, manager
}

func runShell(t *testing.T, home, shell string, args ...string) string {
	t.Helper()
	cmd := exec.Command(shell, args...)
	cmd.Env = []string{"HOME=" + home, "PATH=/usr/bin:/bin", "TERM=dumb", "XDG_CONFIG_HOME=" + filepath.Join(home, ".config")}
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Logf("%s %v: %v\n%s", shell, args, err, out)
	}
	return string(out)
}

// A per-prompt version manager (mise activate, direnv) puts its own codex in
// front of the shims and the user's settings are strict (set -u): the
// interactive shell still reaches Fennec through the function.
func TestShellFunctionsWinOverVersionManagers(t *testing.T) {
	for _, shell := range []string{"zsh", "bash"} {
		t.Run(shell, func(t *testing.T) {
			home, dispatcher, manager := shellHome(t, shell)
			rc := ".zshrc"
			if shell == "bash" {
				rc = ".bashrc"
			}
			// as mise activate does, before Fennec's block
			if err := os.WriteFile(filepath.Join(home, rc), []byte("set -u\nexport PATH=\""+manager+":$PATH\"\n"), 0644); err != nil {
				t.Fatal(err)
			}
			path, _ := exec.LookPath(shell)
			report := InstallShellTargets(ShellTargets{Home: home, Shell: path, Dispatcher: dispatcher})
			if report.Error != "" || len(report.Skipped) != 0 {
				t.Fatalf("report %+v", report)
			}
			if out := runShell(t, home, path, "-i", "-c", "codex hello"); !strings.Contains(out, "DISPATCHED dispatch-stable codex hello") {
				t.Fatalf("interactive codex: %q", out)
			}
			if out := runShell(t, home, path, "-i", "-c", "agent hello"); !strings.Contains(out, "DISPATCHED dispatch-stable agent hello") {
				t.Fatal("agent alias bypassed the dispatcher:", out)
			}
			// the prompt hook moves the shims back in front of the manager
			out := runShell(t, home, path, "-i", "-c", "export PATH=\""+manager+":$PATH\"; fennec_path_front; echo \"P=$PATH\"")
			if !strings.Contains(out, "P="+filepath.Join(home, ".local/share/fennec/shims")+":") {
				t.Fatalf("path after hook: %q", out)
			}
		})
	}
}

// An alias the user chose is theirs: Fennec does not define a function over
// it (fen doctor agents reports the agent as shadowed).
func TestShellFunctionsLeaveUserAliases(t *testing.T) {
	home, dispatcher, _ := shellHome(t, "zsh")
	if err := os.WriteFile(filepath.Join(home, ".zshrc"), []byte("alias codex='echo ALIAS'\n"), 0644); err != nil {
		t.Fatal(err)
	}
	path, _ := exec.LookPath("zsh")
	InstallShellTargets(ShellTargets{Home: home, Shell: path, Dispatcher: dispatcher})
	if out := runShell(t, home, path, "-i", "-c", "codex x"); !strings.Contains(out, "ALIAS x") || strings.Contains(out, "DISPATCHED") {
		t.Fatalf("aliased codex: %q", out)
	}
	// pi has no alias and is Fennec's
	if out := runShell(t, home, path, "-i", "-c", "pi y"); !strings.Contains(out, "DISPATCHED dispatch-stable pi y") {
		t.Fatalf("pi: %q", out)
	}
}

// Interactive zsh always reads .zshrc; non-interactive zsh passes through, so
// InstallShellTargets must not create or edit ~/.zshenv or write env-init.sh.
func TestInstallShellTargetsDoesNotEditZshenv(t *testing.T) {
	home := t.TempDir()
	dispatcher := filepath.Join(home, "fen")
	if err := os.WriteFile(dispatcher, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	report := InstallShellTargets(ShellTargets{Home: home, Shell: "/bin/zsh", Dispatcher: dispatcher})
	if report.Error != "" || len(report.Written) != 1 || report.Written[0] != filepath.Join(home, ".zshrc") {
		t.Fatalf("report %+v", report)
	}
	for _, untouched := range []string{".zshenv", ".local/share/fennec/env-init.sh"} {
		if _, err := os.Lstat(filepath.Join(home, untouched)); !os.IsNotExist(err) {
			t.Fatalf("%s should not have been created: %v", untouched, err)
		}
	}
	script, err := ShellIntegrationFor("zsh", filepath.Join(home, ".local/share/fennec/shims"), dispatcher, map[string]bool{"codex": true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(script, `[ "${precmd_functions[-1]-}" = "fennec_precmd" ] || precmd_functions=(${precmd_functions:#fennec_precmd} fennec_precmd)`) {
		t.Fatalf("zsh precmd_functions reorder is not guarded:\n%s", script)
	}
}

// Fish gets the same functions from its conf.d file.
func TestFishFunctionsDispatch(t *testing.T) {
	home, dispatcher, _ := shellHome(t, "fish")
	path, _ := exec.LookPath("fish")
	report := InstallShellTargets(ShellTargets{Home: home, Shell: path, Dispatcher: dispatcher, XDGConfig: filepath.Join(home, ".config")})
	if report.Error != "" {
		t.Fatalf("report %+v", report)
	}
	if out := runShell(t, home, path, "-i", "-c", "codex hello"); !strings.Contains(out, "DISPATCHED dispatch-stable codex hello") {
		t.Fatalf("fish codex: %q", out)
	}
}

// Removal leaves every startup file as the user had it, byte for byte.
func TestShellTargetsRemoveToTheOriginalBytes(t *testing.T) {
	home, dispatcher, _ := shellHome(t, "zsh")
	path, _ := exec.LookPath("zsh")
	original := "# mine\nexport EDITOR=vim\n"
	for _, name := range []string{".zshrc", ".zshenv"} {
		if err := os.WriteFile(filepath.Join(home, name), []byte(original), 0640); err != nil {
			t.Fatal(err)
		}
		// Set the fixture mode explicitly instead of inheriting the runner's umask.
		if err := os.Chmod(filepath.Join(home, name), 0640); err != nil {
			t.Fatal(err)
		}
	}
	InstallShellTargets(ShellTargets{Home: home, Shell: path, Dispatcher: dispatcher})
	for _, file := range RecordedShellFiles(home) {
		if err := UninstallShellFile(file); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{".zshrc", ".zshenv"} {
		data, err := os.ReadFile(filepath.Join(home, name))
		if err != nil || string(data) != original {
			t.Fatalf("%s after removal: %q %v", name, data, err)
		}
		info, _ := os.Stat(filepath.Join(home, name))
		if info.Mode().Perm() != 0640 {
			t.Fatalf("%s mode %v", name, info.Mode())
		}
	}
}

// A file another tool owns is reported, never written.
func TestShellFileUnwritableReasons(t *testing.T) {
	dir := t.TempDir()
	link := filepath.Join(dir, ".zshrc")
	if err := os.Symlink("/nix/store/does-not-exist-zshrc", link); err != nil {
		t.Fatal(err)
	}
	if got := ShellFileUnwritable(link); got != "broken_link" {
		t.Fatalf("broken link: %q", got)
	}
	if got := ShellFileUnwritable(filepath.Join(dir, "missing")); got != "" {
		t.Fatalf("missing file in writable dir: %q", got)
	}
	if err := os.Mkdir(filepath.Join(dir, "d"), 0700); err != nil {
		t.Fatal(err)
	}
	if got := ShellFileUnwritable(filepath.Join(dir, "d")); got != "not_a_regular_file" {
		t.Fatalf("directory: %q", got)
	}
}

// Only the enabled agents get a function; Cursor brings its agent alias, and
// an agent that is off resolves to the user's own command (FEN-1405).
func TestShellFunctionsCoverOnlyEnabledAgents(t *testing.T) {
	script, err := ShellIntegrationFor("zsh", "/tmp/shims", "/tmp/dispatcher/fen", map[string]bool{"codex": true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(script, "function codex {") {
		t.Fatal("enabled agent has no function")
	}
	for _, name := range []string{"agent", "claude", "cursor-agent", "grok", "pi"} {
		if strings.Contains(script, "function "+name+" {") {
			t.Fatalf("%s is off but got a function", name)
		}
	}
	script, err = ShellIntegrationFor("fish", "/tmp/shims", "/tmp/dispatcher/fen", map[string]bool{"cursor": true})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"agent", "cursor-agent"} {
		if !strings.Contains(script, "    function "+name+"\n") {
			t.Fatalf("cursor is on but %s has no function", name)
		}
	}
	if strings.Contains(script, "    function codex\n") {
		t.Fatal("codex is off but got a fish function")
	}
}

// A shell that is already open follows the change: sourcing the startup file
// again drops the function of an agent that was turned off, and once the
// shims directory is gone the prompt hook removes Fennec's functions, its PATH
// entry and itself.
func TestOpenShellFollowsDisabledAgentsAndWithdrawal(t *testing.T) {
	for _, shell := range []string{"zsh", "bash"} {
		t.Run(shell, func(t *testing.T) {
			home, dispatcher, manager := shellHome(t, shell)
			path, _ := exec.LookPath(shell)
			shims := filepath.Join(home, ".local/share/fennec/shims")
			if err := os.WriteFile(filepath.Join(manager, "pi"), []byte("#!/bin/sh\necho MISE-PI \"$@\"\n"), 0755); err != nil {
				t.Fatal(err)
			}
			both, err := ShellIntegrationFor(shell, shims, dispatcher, map[string]bool{"codex": true, "pi": true})
			if err != nil {
				t.Fatal(err)
			}
			one, err := ShellIntegrationFor(shell, shims, dispatcher, map[string]bool{"codex": true})
			if err != nil {
				t.Fatal(err)
			}
			hook := "eval \"$PROMPT_COMMAND\""
			if shell == "zsh" {
				hook = "fennec_precmd"
			}
			script := "PATH=\"" + manager + ":$PATH\"\n" + both + "\npi a\n" + one + "\npi b\ncodex c\n" +
				"rmdir \"$fennec_shims\"\n" + hook + "\ncodex d\necho \"P=$PATH\"\n" + hook + "\necho done\n"
			out := runShell(t, home, path, "-c", script)
			for _, want := range []string{"DISPATCHED dispatch-stable pi a", "MISE-PI b", "DISPATCHED dispatch-stable codex c", "MISE d", "done"} {
				if !strings.Contains(out, want) {
					t.Fatalf("missing %q in %q", want, out)
				}
			}
			if strings.Contains(out, shims) {
				t.Fatalf("shims stayed on PATH after withdrawal: %q", out)
			}
		})
	}
}
