package uninstall

import (
	"os"
	"path/filepath"
	"testing"
)

func fixtureApp(t *testing.T, root, id string) string {
	t.Helper()
	dir := filepath.Join(root, "Contents/MacOS")
	if err := os.MkdirAll(dir, 0700); err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(root, "Contents/Info.plist"), []byte(`<?xml version="1.0"?><plist><dict><key>CFBundleIdentifier</key><string>`+id+`</string></dict></plist>`), 0600)
	binary := filepath.Join(dir, "fen")
	os.WriteFile(binary, []byte("fixture"), 0700)
	return binary
}
func TestDevelopmentUninstallKeepsRepositoryAndNativeCredentials(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(home, "repo")
	os.MkdirAll(repo, 0700)
	os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module fennec\n"), 0600)
	binary := fixtureApp(t, filepath.Join(repo, "build/Fennec.app"), "com.runta.fennec")
	fixtureApp(t, filepath.Join(repo, "build/Fennec.before-update.app"), "com.runta.fennec")
	fixtureApp(t, filepath.Join(repo, "build/Fennec-unrelated.app"), "com.other.app")
	native := filepath.Join(home, ".codex/auth.json")
	os.MkdirAll(filepath.Dir(native), 0700)
	os.WriteFile(native, []byte("private-fixture"), 0600)
	plan, err := DiscoverLocal(home, binary, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	// Restrict the test plan to the disposable test tree, never host Applications.
	var apps []string
	for _, app := range plan.Apps {
		if filepath.Dir(app) == filepath.Join(repo, "build") {
			apps = append(apps, app)
		}
	}
	if len(apps) != 2 {
		t.Fatal("development archives not inventoried", apps)
	}
	for _, path := range plan.Data {
		os.MkdirAll(filepath.Dir(path), 0700)
	}
	config := filepath.Join(home, ".config/fennec/settings.json")
	os.MkdirAll(filepath.Dir(config), 0700)
	os.WriteFile(config, []byte(`{"fixture":true}`), 0600)
	share := filepath.Join(home, ".local/share/fennec/state")
	os.MkdirAll(filepath.Dir(share), 0700)
	os.WriteFile(share, []byte("state"), 0600)
	if err := plan.RemoveData(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(share); !os.IsNotExist(err) {
		t.Fatal("Fennec data was not removed")
	}
	if _, err := os.Stat(config); err != nil {
		t.Fatal("config was removed without purge")
	}
	plan.IncludeConfig()
	if err := plan.RemoveData(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(config); !os.IsNotExist(err) {
		t.Fatal("config was not removed with purge")
	}
	if err := RemoveLocalApps(apps); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{native, filepath.Join(repo, "go.mod"), filepath.Join(repo, "build/Fennec-unrelated.app/Contents/Info.plist")} {
		if _, err := os.Stat(path); err != nil {
			t.Fatal("unrelated data removed", path)
		}
	}
}
func TestUninstallRejectsUnreviewedDataPaths(t *testing.T) {
	home := t.TempDir()
	outside := filepath.Join(home, "work")
	os.Mkdir(outside, 0700)
	p := LocalPlan{Home: home, Data: []string{outside}}
	if err := p.RemoveData(); err == nil {
		t.Fatal("unrelated path accepted")
	}
	if _, err := os.Stat(outside); err != nil {
		t.Fatal("unrelated path removed")
	}
}

func TestUninstallIncludesRegisteredDevelopmentAppFromAnotherCopy(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	repo := filepath.Join(home, "repo")
	os.MkdirAll(repo, 0700)
	os.WriteFile(filepath.Join(repo, "go.mod"), []byte("module fennec\n"), 0600)
	registered := fixtureApp(t, filepath.Join(repo, "build/Fennec.app"), "com.runta.fennec")
	archive := filepath.Join(repo, "build/Fennec.previous.app")
	fixtureApp(t, archive, "com.runta.fennec")
	source := fixtureApp(t, filepath.Join(home, "Downloads/Fennec.app"), "com.runta.fennec")
	agentDir := filepath.Join(home, "Library/LaunchAgents")
	os.MkdirAll(agentDir, 0700)
	plist := `<plist><dict><key>ProgramArguments</key><array><string>` + registered + `</string><string>control-daemon</string></array><key>Label</key><string>com.runta.fennec.daemon</string></dict></plist>`
	os.WriteFile(filepath.Join(agentDir, "com.runta.fennec.daemon.plist"), []byte(plist), 0600)
	plan, err := DiscoverLocal(home, source, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	present := map[string]bool{}
	for _, app := range plan.Apps {
		present[app] = true
	}
	if !present[filepath.Dir(filepath.Dir(filepath.Dir(registered)))] || !present[archive] {
		t.Fatal("active development installation left behind")
	}
}

func TestInstallerBackupsAreIncludedWithoutDeletingOtherApps(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	source := fixtureApp(t, filepath.Join(home, "Applications/Fennec.app"), "com.runta.fennec")
	backup := filepath.Join(home, "Applications/.fennec-update-fixture/Fennec.app")
	fixtureApp(t, backup, "com.runta.fennec")
	other := filepath.Join(home, "Applications/.fennec-update-other/Fennec.app")
	fixtureApp(t, other, "other.application")
	plan, err := DiscoverLocal(home, source, nil, "", "")
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, app := range plan.Apps {
		if app == other {
			t.Fatal("unrelated app included")
		}
		if app == backup {
			found = true
		}
	}
	if !found {
		t.Fatal("installer backup omitted")
	}
	if err := RemoveLocalApps([]string{backup}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Dir(backup)); !os.IsNotExist(err) {
		t.Fatal("empty installer backup directory retained")
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatal("unrelated backup removed")
	}
}

func TestStandaloneUninstallFilesAndPurge(t *testing.T) {
	home, _ := filepath.EvalSymlinks(t.TempDir())
	fen := filepath.Join(home, ".local/bin/fen")
	share := filepath.Join(home, ".local/share/fennec")
	helpers := []string{filepath.Join(share, "fennec-terminal-linux-amd64"), filepath.Join(share, "fennec-terminal-linux-arm64")}
	config := filepath.Join(home, ".config/fennec/settings.json")
	for _, p := range append([]string{fen, config}, helpers...) {
		os.MkdirAll(filepath.Dir(p), 0700)
		os.WriteFile(p, []byte("x"), 0755)
	}
	other := filepath.Join(home, ".local/bin/other")
	os.WriteFile(other, []byte("x"), 0755)
	if _, err := DiscoverLocal(home, other, nil, "", ""); err == nil {
		t.Fatal("non-fen executable accepted")
	}
	if err := (LocalPlan{Home: home, Binary: fen, Files: []string{other}}).RemoveFiles(); err == nil {
		t.Fatal("unreviewed file path accepted")
	}
	plan, err := DiscoverLocal(home, fen, nil, "", "")
	if err != nil || plan.RemoveData() != nil || plan.RemoveFiles() != nil {
		t.Fatalf("default uninstall failed: %v", err)
	}
	for _, gone := range append([]string{fen}, helpers...) {
		if _, err := os.Stat(gone); !os.IsNotExist(err) {
			t.Fatalf("%s was not removed", gone)
		}
	}
	if _, err := os.Stat(config); err != nil {
		t.Fatal("config removed by default")
	}
	plan.IncludeConfig()
	if err := plan.RemoveData(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(config); !os.IsNotExist(err) {
		t.Fatal("config not removed with purge")
	}
}
