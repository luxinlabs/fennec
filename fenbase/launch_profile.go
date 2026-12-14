package fenbase

import (
	"debug/elf"
	"encoding/json"
	"errors"
	"fennec/internal/agent"
	"fennec/internal/agentservice"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"sort"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// installedLaunch describes how Fenbase starts an agent that its own
// installer (agents.install) put into a user's workspace service home, so a
// new server needs no hand-written config.json.harnesses entry.
type installedLaunch struct {
	arguments []string
	network   []string
	native    func(script string) []string
}

var multiProviderNetwork = []string{
	"api.anthropic.com:443",
	"api.openai.com:443",
	"chatgpt.com:443",
	"auth.openai.com:443",
	"generativelanguage.googleapis.com:443",
	"api.x.ai:443",
	"openrouter.ai:443",
	"api.groq.com:443",
	"api.mistral.ai:443",
}

var installedLaunches = map[string]installedLaunch{
	"codex": {
		arguments: []string{"app-server", "--listen", "stdio://"},
		// ChatGPT's installed-plugin synchronization downloads signed bundles
		// from these regional storage hosts (FEN-1400). Keep exact HTTPS
		// destinations: neither arbitrary hosts nor a content-domain wildcard.
		network: []string{
			"chatgpt.com:443", "api.openai.com:443", "auth.openai.com:443",
			"sdmntprcentralus.oaiusercontent.com:443",
			"sdmntprkoreacentral.oaiusercontent.com:443",
			"sdmntprnortheu.oaiusercontent.com:443",
			"sdmntprsouthcentralus.oaiusercontent.com:443",
			"sdmntprwestus.oaiusercontent.com:443",
			"sdmntprwestus3.oaiusercontent.com:443",
		},
		// The npm package's bin/codex.js only locates this platform binary;
		// the sandbox runs the binary itself, so no node runtime is exposed.
		native: func(script string) []string {
			root := filepath.Join(filepath.Dir(filepath.Dir(script)), "node_modules", "@openai", "codex-linux-x64", "vendor", "*")
			return []string{filepath.Join(root, "bin", "codex"), filepath.Join(root, "codex", "codex")}
		},
	},
	"claude": {
		arguments: []string{"--print", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose"},
		network:   []string{"api.anthropic.com:443", "claude.ai:443", "console.anthropic.com:443", "platform.claude.com:443"},
	},
	"agy": {
		arguments: []string{"acp"},
		network: []string{
			"oauth2.googleapis.com:443",
			"aiplatform.googleapis.com:443",
			"global-aiplatform.googleapis.com:443",
			"us-central1-aiplatform.googleapis.com:443",
			"cloudcode-pa.googleapis.com:443",
			"daily-cloudcode-pa.sandbox.googleapis.com:443",
			"antigravity-pa.googleapis.com:443",
			"generativelanguage.googleapis.com:443",
			"www.googleapis.com:443",
		},
	},
	"pi": {
		arguments: []string{"--mode", "rpc"},
		network:   multiProviderNetwork,
	},
	"kimi": {
		arguments: []string{"acp"},
		network:   []string{"api.kimi.com:443", "auth.kimi.com:443", "api.moonshot.ai:443", "api.moonshot.cn:443"},
	},
	"zcode": {
		arguments: []string{"app-server", "--stdio"},
		network:   []string{"api.z.ai:443", "z.ai:443", "open.bigmodel.cn:443", "bigmodel.cn:443"},
	},
	"opencode": {
		arguments: []string{"acp"},
		network:   append(append([]string{}, multiProviderNetwork...), "opencode.ai:443"),
	},
	"grok": {
		arguments: []string{"agent", "--no-leader", "stdio"},
		network:   []string{"cli-chat-proxy.grok.com:443", "grok.com:443", "api.x.ai:443", "accounts.x.ai:443", "x.ai:443"},
	},
	"cursor": {
		arguments: []string{"acp"},
		network: []string{
			"api2.cursor.sh:443",
			"api3.cursor.sh:443",
			"api4.cursor.sh:443",
			"agent.api5.cursor.sh:443",
			"agentn.api5.cursor.sh:443",
			"agent.global.api5.cursor.sh:443",
			"agentn.global.api5.cursor.sh:443",
			"global.api5.cursor.sh:443",
			"us-only.gcpp.cursor.sh:443",
			"repo42.cursor.sh:443",
			"cursor.sh:443",
			"api.cursor.com:443",
			"api.origin.cursor.com:443",
			"www.cursor.com:443",
			"authenticator.cursor.sh:443",
		},
	},
}

// launchProfile returns the operator's profile for a harness, or the one
// derived from the agent installed in this service home.
func (server *Server) launchProfile(home, harness string) (HarnessConfig, error) {
	if config, exists := server.Config.Harnesses[harness]; exists && len(config.Command) > 0 {
		return config, nil
	}
	id := agent.ConfigID(harness)
	launch, known := installedLaunches[id]
	path := installedBinary(home, id)
	if !known || path == "" {
		return HarnessConfig{}, errors.New("harness launch profile not configured")
	}
	binary, err := filepath.EvalSymlinks(path)
	if err != nil {
		return HarnessConfig{}, errors.New("installed agent executable is unavailable")
	}
	config := HarnessConfig{RemoteToolsOnly: true, NetworkAllow: append([]string{}, launch.network...)}
	command, readOnly, version, err := resolveInstalledCommand(home, id, binary, launch)
	if err != nil {
		return HarnessConfig{}, err
	}
	config.Command = command
	config.ReadOnly = readOnly
	config.Version = version
	return config, nil
}

func resolveInstalledCommand(home, id, binary string, launch installedLaunch) ([]string, []string, string, error) {
	if nativeExecutable(binary) {
		pkgDir := filepath.Dir(filepath.Dir(binary))
		if version := packageVersion(pkgDir); version != "" {
			return append([]string{binary}, launch.arguments...), []string{pkgDir}, version, nil
		}
		return append([]string{binary}, launch.arguments...), []string{filepath.Dir(binary)}, "", nil
	}
	if launch.native != nil {
		for _, pattern := range launch.native(binary) {
			matches, _ := filepath.Glob(pattern)
			if len(matches) == 1 && nativeExecutable(matches[0]) {
				platform := filepath.Dir(filepath.Dir(matches[0]))
				return append([]string{matches[0]}, launch.arguments...), []string{platform}, packageVersion(filepath.Dir(filepath.Dir(platform))), nil
			}
		}
		return nil, nil, "", errors.New("installed agent has no native executable for this server")
	}
	if id == "cursor" {
		dir := filepath.Dir(binary)
		node := filepath.Join(dir, "node")
		script := filepath.Join(dir, "index.js")
		if !nativeExecutable(node) {
			return nil, nil, "", errors.New("installed Cursor CLI runtime is unavailable")
		}
		if info, err := os.Stat(script); err != nil || !info.Mode().IsRegular() {
			return nil, nil, "", errors.New("installed Cursor CLI script is unavailable")
		}
		return append([]string{node, "--disable-sigusr1", script}, launch.arguments...), []string{dir}, packageVersion(dir), nil
	}
	header, err := readFilePrefix(binary, 1024)
	if err != nil || !strings.HasPrefix(header, "#!") {
		return nil, nil, "", errors.New("installed agent has no native executable for this server")
	}
	if id == "zcode" {
		for _, line := range strings.Split(header, "\n") {
			fields := strings.Fields(line)
			if len(fields) == 4 && fields[0] == "exec" && fields[3] == `"$@"` {
				nodePath := strings.Trim(fields[1], `"`)
				scriptPath := strings.Trim(fields[2], `"`)
				if !filepath.IsAbs(nodePath) || !filepath.IsAbs(scriptPath) {
					continue
				}
				node, err := filepath.EvalSymlinks(nodePath)
				if err != nil || !nativeExecutable(node) {
					return nil, nil, "", errors.New("installed ZCode runtime is unavailable")
				}
				script, err := filepath.EvalSymlinks(scriptPath)
				if err != nil {
					return nil, nil, "", errors.New("installed ZCode script is unavailable")
				}
				stage := filepath.Dir(binary)
				return append([]string{node, script}, launch.arguments...), uniquePaths(stage, filepath.Dir(node), filepath.Dir(script)), packageVersion(filepath.Dir(filepath.Dir(script))), nil
			}
		}
		return nil, nil, "", errors.New("installed ZCode wrapper is unsupported")
	}
	firstLine, _, _ := strings.Cut(header, "\n")
	if !strings.Contains(firstLine, "node") {
		return nil, nil, "", errors.New("installed agent uses an unsupported script interpreter")
	}
	node, err := installedNode(home)
	if err != nil {
		return nil, nil, "", err
	}
	pkgRoot, version := nodePackageRoot(binary)
	return append([]string{node, binary}, launch.arguments...), uniquePaths(filepath.Dir(node), pkgRoot), version, nil
}

func installedNode(home string) (string, error) {
	candidates := []string{filepath.Join(home, ".local/fennec/node/bin/node")}
	if path, err := exec.LookPath("node"); err == nil && path != "" {
		candidates = append(candidates, path)
	}
	for _, candidate := range candidates {
		resolved, err := filepath.EvalSymlinks(candidate)
		if err == nil && nativeExecutable(resolved) {
			return resolved, nil
		}
	}
	return "", errors.New("installed agent requires a node runtime")
}

func nodePackageRoot(script string) (string, string) {
	dir := filepath.Dir(script)
	version := ""
	current := dir
	for i := 0; i < 6; i++ {
		if version == "" {
			version = packageVersion(current)
		}
		if filepath.Base(current) == "node_modules" {
			return current, version
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	return filepath.Dir(dir), version
}

func readFilePrefix(path string, limit int) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	buf := make([]byte, limit)
	n, err := file.Read(buf)
	if n == 0 && err != nil {
		return "", err
	}
	return string(buf[:n]), nil
}

func uniquePaths(paths ...string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if p == "" {
			continue
		}
		cleaned := filepath.Clean(p)
		if !slices.Contains(out, cleaned) {
			out = append(out, cleaned)
		}
	}
	return out
}

func nativeExecutable(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&0111 == 0 {
		return false
	}
	file, err := elf.Open(path)
	if err != nil {
		return false
	}
	file.Close()
	return true
}

func packageVersion(directory string) string {
	data, err := os.ReadFile(filepath.Join(directory, "package.json"))
	if err != nil {
		return ""
	}
	var manifest struct {
		Version string `json:"version"`
	}
	if json.Unmarshal(data, &manifest) != nil || len(manifest.Version) > 80 {
		return ""
	}
	return manifest.Version
}

// activeProfile returns the agent's provider profile. An account that was
// imported or restored into the service home (providers.import) but never
// went through provider.accounts has no profile revision yet, and a session
// only receives credentials from a revised profile; this enables the native
// profile the same way provider.accounts does once the account is signed in.
func activeProfile(service agentservice.Service, harness string) (agentservice.Profile, error) {
	profile, err := service.Profile(harness)
	if err != nil || profile.Revision != 0 || profile.Mode != "native" {
		return profile, err
	}
	id := agent.ConfigID(harness)
	account, err := service.Account(id)
	if err != nil {
		return profile, nil
	}
	if account.Status != "signed_in" {
		if restoreNativeFromMagpie(service.Scope.Home, id) {
			account, err = service.Account(id)
		}
	}
	if err != nil || account.Status != "signed_in" {
		return profile, nil
	}
	return service.Configure(agentservice.Profile{Agent: harness, Mode: "native"})
}

// restoreNativeFromMagpie restores a single unambiguous imported login from
// Magpie's logins.json into the scoped native credential store when no native
// credential file exists yet. Mirrors RestoreScopedCodexIdentity for agents
// whose nativeAuth file is stored directly in logins.json.
func restoreNativeFromMagpie(home, id string) bool {
	target, ok := map[string]string{
		"claude": ".local/fennec/native/claude/.credentials.json",
		"kimi":   ".local/fennec/native/kimi/credentials/kimi-code.json",
		"grok":   ".local/fennec/native/grok/auth.json",
		"zcode":  ".local/fennec/native/zcode/credentials.json",
	}[id]
	if !ok {
		return false
	}
	dest := filepath.Join(home, target)
	if _, err := os.Lstat(dest); err == nil || !os.IsNotExist(err) {
		return false
	}
	data, err := os.ReadFile(filepath.Join(home, ".config/magpie/logins.json"))
	if err != nil {
		return false
	}
	var entries []map[string]any
	if json.Unmarshal(data, &entries) != nil {
		return false
	}
	var matched []any
	for _, entry := range entries {
		if entry["agent"] != id || entry["on"] != true {
			continue
		}
		if truthyField(entry["hidden"]) || truthyField(entry["home"]) || truthyField(entry["accessOnly"]) || entry["auth"] == nil {
			continue
		}
		matched = append(matched, entry["auth"])
	}
	if len(matched) != 1 {
		return false
	}
	raw, err := json.Marshal(matched[0])
	if err != nil || len(raw) == 0 {
		return false
	}
	if err := privateConfig(home, target, raw); err != nil {
		return false
	}
	return true
}

func truthyField(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case string:
		return v != ""
	case float64:
		return v != 0
	case []any:
		return len(v) > 0
	case map[string]any:
		return len(v) > 0
	default:
		return false
	}
}

// ensureKimiDefaultModel fills in default_model in the session's private Kimi
// config.toml when native credential sync stripped a Magpie-only default_model,
// leaving Kimi ACP with no default model selected.
func ensureKimiDefaultModel(home string) {
	rel := ".local/fennec/native/kimi/config.toml"
	data, err := os.ReadFile(filepath.Join(home, rel))
	if err != nil {
		return
	}
	var doc map[string]any
	if toml.Unmarshal(data, &doc) != nil || doc == nil {
		return
	}
	if current, _ := doc["default_model"].(string); strings.TrimSpace(current) != "" {
		return
	}
	models, _ := doc["models"].(map[string]any)
	if len(models) == 0 {
		return
	}
	chosen := ""
	for _, preferred := range []string{"kimi-code/k3.1-pro", "kimi-code/k3", "kimi-code/kimi-for-coding"} {
		if _, ok := models[preferred]; ok {
			chosen = preferred
			break
		}
	}
	if chosen == "" {
		keys := make([]string, 0, len(models))
		for k := range models {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		chosen = keys[0]
	}
	doc["default_model"] = chosen
	encoded, err := toml.Marshal(doc)
	if err != nil {
		return
	}
	_ = privateConfig(home, rel, encoded)
}
