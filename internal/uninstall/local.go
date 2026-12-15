package uninstall

import (
	"bytes"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

type LocalPlan struct {
	Home       string   `json:"home"`
	App        string   `json:"app"`
	Apps       []string `json:"apps"`
	Binary     string   `json:"binary,omitempty"`
	Files      []string `json:"files,omitempty"`
	Data       []string `json:"data"`
	ShellFiles []string `json:"shell_files"`
	Entries    []string `json:"entries"`
}

var installHelpers = []string{
	"fennec-terminal-linux-amd64",
	"fennec-terminal-linux-arm64",
}

// configuration is what Fennec keeps for the user on the Mac: account,
// settings, cloud connection state, caches and WebView storage.
var configuration = []string{
	".config/fennec", ".local/share/fennec",
	"Library/Caches/com.runta.fennec", "Library/WebKit/com.runta.fennec", "Library/HTTPStorages/com.runta.fennec",
	"Library/Application Support/com.runta.fennec", "Library/Saved Application State/com.runta.fennec.savedState",
	"Library/Preferences/com.runta.fennec.plist",
}

var localData = append(append([]string{}, configuration...),
	"Library/LaunchAgents/com.runta.fennec.daemon.plist",
	"Library/LaunchAgents/com.runta.fennec.cleanup.plist", "Library/Logs/Fennec",
)

// RemoveConfiguration deletes Fennec's configuration when the application is
// removed (FEN-29), so a reinstall starts like a first install. Logs stay for
// support; the Keychain item and the cloud computer are not touched.
func RemoveConfiguration(home string) error {
	if !filepath.IsAbs(home) || filepath.Clean(home) == "/" {
		return fmt.Errorf("user home required")
	}
	paths := make([]string, 0, len(configuration))
	for _, relative := range configuration {
		paths = append(paths, filepath.Join(home, relative))
	}
	return removeLocalPaths(paths)
}

func BundleID(app string) (string, error) {
	info, err := os.Lstat(app)
	if err != nil || !info.IsDir() || !strings.EqualFold(filepath.Ext(app), ".app") {
		return "", fmt.Errorf("Fennec application bundle required")
	}
	file, err := os.Open(filepath.Join(app, "Contents/Info.plist"))
	if err != nil {
		return "", err
	}
	defer file.Close()
	decoder := xml.NewDecoder(io.LimitReader(file, 1<<20))
	want := false
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "key":
			var key string
			if err := decoder.DecodeElement(&key, &start); err != nil {
				return "", err
			}
			want = key == "CFBundleIdentifier"
		case "string":
			var value string
			if err := decoder.DecodeElement(&value, &start); err != nil {
				return "", err
			}
			if want {
				return value, nil
			}
		}
	}
	return "", fmt.Errorf("bundle identifier missing")
}
func DiscoverLocal(home, executable string, entries []string, zdot, xdg string) (LocalPlan, error) {
	if resolved, err := filepath.EvalSymlinks(home); err == nil {
		home = resolved
	}
	if resolved, err := filepath.EvalSymlinks(executable); err == nil {
		executable = resolved
	}
	plan := LocalPlan{Home: filepath.Clean(home), Entries: entries}
	if !filepath.IsAbs(home) || home == string(filepath.Separator) {
		return plan, fmt.Errorf("user home required")
	}
	if filepath.Base(filepath.Dir(executable)) != "MacOS" {
		info, err := os.Lstat(executable)
		if err != nil || !info.Mode().IsRegular() || filepath.Base(executable) != "fen" {
			return plan, fmt.Errorf("run uninstall from an installed fen binary or Fennec.app")
		}
		plan.Binary = executable
		share := filepath.Clean(filepath.Join(filepath.Dir(executable), "..", "share", "fennec"))
		plan.Files = []string{executable}
		for _, name := range installHelpers {
			plan.Files = append(plan.Files, filepath.Join(share, name))
		}
		plan.Data = []string{filepath.Join(home, ".local/share/fennec")}
		for _, rel := range []string{"Library/LaunchAgents/com.runta.fennec.daemon.plist", "Library/LaunchAgents/com.runta.fennec.cleanup.plist"} {
			path := filepath.Join(home, rel)
			if _, err := os.Lstat(path); err == nil {
				plan.Data = append(plan.Data, path)
			}
		}
		sort.Strings(plan.Data)
		shellFiles, err := discoverShellFiles(home, zdot, xdg)
		if err != nil {
			return plan, err
		}
		plan.ShellFiles = shellFiles
		sort.Strings(plan.Files)
		return plan, nil
	}
	plan.App = filepath.Dir(filepath.Dir(filepath.Dir(executable)))
	if id, err := BundleID(plan.App); err != nil || id != "com.runta.fennec" {
		return plan, fmt.Errorf("Fennec bundle identity could not be verified")
	}
	candidates := []string{plan.App, filepath.Join(home, "Applications/Fennec.app"), "/Applications/Fennec.app"}
	if registered := registeredApplication(home); registered != "" {
		candidates = append(candidates, registered)
	}
	for _, candidate := range append([]string{}, candidates...) {
		parent := filepath.Dir(candidate)
		if strings.HasPrefix(filepath.Base(parent), ".fennec-update-") {
			parent = filepath.Dir(parent)
		}
		matches, _ := filepath.Glob(filepath.Join(parent, ".fennec-update-*", "Fennec.app"))
		candidates = append(candidates, matches...)
	}
	// Development archives are scoped to the current app's build directory.
	caches := map[string]bool{}
	for _, candidate := range append([]string{}, candidates...) {
		if filepath.Base(filepath.Dir(candidate)) == "build" {
			module, err := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(candidate)), "go.mod"))
			if err == nil && bytes.HasPrefix(module, []byte("module fennec\n")) {
				matches, _ := filepath.Glob(filepath.Join(filepath.Dir(candidate), "Fennec*.app"))
				candidates = append(candidates, matches...)
				caches[filepath.Join(filepath.Dir(candidate), "credential-helper-cache")] = true
			}
		}
	}
	for cache := range caches {
		plan.Data = append(plan.Data, cache)
	}
	seen := map[string]bool{}
	for _, app := range candidates {
		if seen[app] {
			continue
		}
		seen[app] = true
		if id, err := BundleID(app); err == nil && id == "com.runta.fennec" {
			plan.Apps = append(plan.Apps, app)
		}
	}
	for _, relative := range localData {
		if relative != ".config/fennec" {
			plan.Data = append(plan.Data, filepath.Join(home, relative))
		}
	}
	shellFiles, err := discoverShellFiles(home, zdot, xdg)
	if err != nil {
		return plan, err
	}
	plan.ShellFiles = shellFiles
	sort.Strings(plan.Apps)
	sort.Strings(plan.Data)
	sort.Strings(plan.Entries)
	return plan, nil
}

func discoverShellFiles(home, zdot, xdg string) ([]string, error) {
	var files []string
	for _, name := range []string{".zshenv", ".zshrc", ".bashrc", ".bash_profile", ".bash_login", ".profile"} {
		files = append(files, filepath.Join(home, name))
	}
	if filepath.IsAbs(zdot) && filepath.Clean(zdot) != filepath.Clean(home) {
		files = append(files, filepath.Join(zdot, ".zshenv"), filepath.Join(zdot, ".zshrc"))
	}
	if xdg == "" {
		xdg = filepath.Join(home, ".config")
	}
	if !filepath.IsAbs(xdg) {
		return nil, fmt.Errorf("absolute shell config directory required")
	}
	files = append(files, filepath.Join(xdg, "fish/conf.d/fennec.fish"))
	if raw, err := os.ReadFile(filepath.Join(home, ".local/share/fennec/shell-files.json")); err == nil && len(raw) <= 65536 {
		var recorded []string
		if json.Unmarshal(raw, &recorded) == nil {
			for _, item := range recorded {
				cleaned := filepath.Clean(item)
				if filepath.IsAbs(cleaned) && cleaned != string(filepath.Separator) && !strings.ContainsAny(cleaned, "\x00\r\n") {
					files = append(files, cleaned)
				}
			}
		}
	}
	seen := map[string]bool{}
	dedup := make([]string, 0, len(files))
	for _, item := range files {
		cleaned := filepath.Clean(item)
		if !seen[cleaned] {
			seen[cleaned] = true
			dedup = append(dedup, cleaned)
		}
	}
	sort.Strings(dedup)
	return dedup, nil
}

func (p *LocalPlan) IncludeConfig() {
	config := filepath.Join(p.Home, ".config/fennec")
	for _, existing := range p.Data {
		if existing == config {
			return
		}
	}
	p.Data = append(p.Data, config)
	sort.Strings(p.Data)
}

func (p LocalPlan) RemoveFiles() error {
	if p.Binary == "" {
		if len(p.Files) > 0 {
			return fmt.Errorf("uninstall file path is outside Fennec's allowlist")
		}
		return nil
	}
	if !filepath.IsAbs(p.Binary) || filepath.Base(p.Binary) != "fen" {
		return fmt.Errorf("invalid fen binary path")
	}
	share := filepath.Clean(filepath.Join(filepath.Dir(p.Binary), "..", "share", "fennec"))
	allowed := map[string]bool{p.Binary: true}
	for _, name := range installHelpers {
		allowed[filepath.Join(share, name)] = true
	}
	for _, path := range p.Files {
		if !allowed[path] {
			return fmt.Errorf("uninstall file path is outside Fennec's allowlist")
		}
	}
	if err := removeLocalPaths(p.Files); err != nil {
		return err
	}
	_ = os.Remove(share)
	return nil
}

// Data removal is limited to the reviewed allowlist. Never follow a symlink in
// a parent directory or remove the repository containing a development bundle.
func removeLocalPaths(paths []string) error {
	for _, path := range paths {
		if !filepath.IsAbs(path) || filepath.Clean(path) == "/" {
			return fmt.Errorf("invalid uninstall path")
		}
		parent := filepath.Dir(path)
		real, err := filepath.EvalSymlinks(parent)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return err
		}
		if filepath.Clean(real) != filepath.Clean(parent) {
			return fmt.Errorf("uninstall parent is a symbolic link; contents preserved")
		}
		if err := os.RemoveAll(path); err != nil {
			return err
		}
	}
	return nil
}

func (p LocalPlan) RemoveData() error {
	if !filepath.IsAbs(p.Home) || filepath.Clean(p.Home) == "/" {
		return fmt.Errorf("user home required")
	}
	allowed := map[string]bool{}
	for _, relative := range localData {
		allowed[filepath.Join(p.Home, relative)] = true
	}
	for _, app := range p.Apps {
		if filepath.Base(filepath.Dir(app)) == "build" {
			module, err := os.ReadFile(filepath.Join(filepath.Dir(filepath.Dir(app)), "go.mod"))
			if err == nil && bytes.HasPrefix(module, []byte("module fennec\n")) {
				allowed[filepath.Join(filepath.Dir(app), "credential-helper-cache")] = true
			}
		}
	}
	for _, path := range p.Data {
		if !allowed[path] {
			return fmt.Errorf("uninstall data path is outside Fennec's allowlist")
		}
	}
	return removeLocalPaths(p.Data)
}
func RemoveLocalApps(apps []string) error {
	for _, app := range apps {
		if _, err := os.Lstat(app); os.IsNotExist(err) {
			continue
		}
		id, err := BundleID(app)
		if err != nil || id != "com.runta.fennec" {
			return fmt.Errorf("application changed since uninstall preview; preserved")
		}
		if err := os.RemoveAll(app); err != nil {
			return err
		}
		if parent := filepath.Dir(app); strings.HasPrefix(filepath.Base(parent), ".fennec-update-") {
			_ = os.Remove(parent)
		} // Only remove an empty installer backup directory.
	}
	return nil
}

// InstalledApplications returns verified Fennec Mac app bundles at standard
// locations or referenced by the daemon LaunchAgent plist.
func InstalledApplications(home string) []string {
	candidates := []string{filepath.Join(home, "Applications/Fennec.app"), "/Applications/Fennec.app", registeredApplication(home)}
	seen := map[string]bool{}
	var apps []string
	for _, app := range candidates {
		if app == "" {
			continue
		}
		cleaned := filepath.Clean(app)
		if !seen[cleaned] {
			seen[cleaned] = true
			if id, err := BundleID(cleaned); err == nil && id == "com.runta.fennec" {
				apps = append(apps, cleaned)
			}
		}
	}
	sort.Strings(apps)
	return apps
}

// A DMG or second app copy may not be the bundle that owns the running daemon.
// Include the registered bundle so uninstall cannot leave it recreating state.
func registeredApplication(home string) string {
	file, err := os.Open(filepath.Join(home, "Library/LaunchAgents/com.runta.fennec.daemon.plist"))
	if err != nil {
		return ""
	}
	defer file.Close()
	decoder := xml.NewDecoder(io.LimitReader(file, 1<<20))
	key, label, binary := "", "", ""
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ""
		}
		start, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		switch start.Name.Local {
		case "key":
			if decoder.DecodeElement(&key, &start) != nil {
				return ""
			}
		case "string":
			var value string
			if decoder.DecodeElement(&value, &start) != nil {
				return ""
			}
			if key == "Label" {
				label = value
			}
		case "array":
			if key == "ProgramArguments" {
				var values struct {
					Strings []string `xml:"string"`
				}
				if decoder.DecodeElement(&values, &start) != nil {
					return ""
				}
				if len(values.Strings) > 0 {
					binary = values.Strings[0]
				}
			}
		}
	}
	if label != "com.runta.fennec.daemon" || !filepath.IsAbs(binary) || filepath.Base(filepath.Dir(binary)) != "MacOS" {
		return ""
	}
	app := filepath.Dir(filepath.Dir(filepath.Dir(binary)))
	if id, err := BundleID(app); err != nil || id != "com.runta.fennec" {
		return ""
	}
	return app
}
