package cli

import (
	"context"
	"encoding/json"
	"fennec/internal/agent"
	"fennec/internal/agentcmd"
	"fennec/internal/control"
	"fennec/internal/runta"
	"fennec/internal/sandbox"
	"fennec/internal/syncengine"
	"fennec/internal/telemetry"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"strings"
	"sync"
)

type desktopSettings struct {
	changes sync.Mutex
	mu      sync.Mutex
	path    string
	value   desktopPreferences
	// changed is closed and replaced after every saved change, so the
	// Desktop window can wait for the menu bar's edits (FEN-588).
	changed chan struct{}
}
type desktopPreferences struct {
	Revision                   uint64   `json:"revision"`
	Magpie                     bool     `json:"magpie"`
	MagpieOffAgents            []string `json:"magpie_off_agents,omitempty"`
	DisabledAgents             []string `json:"disabled_agents,omitempty"`
	CloudEnableConfirmedAgents []string `json:"cloud_enable_confirmed_agents,omitempty"`
	NoAutoUpdate               bool     `json:"no_auto_update,omitempty"`
	UpdateSkip                 string   `json:"update_skip,omitempty"`
	// NoTelemetry turns off usage telemetry (internal/telemetry reads it
	// straight from settings.json; docs/telemetry.md). On by default.
	NoTelemetry    bool     `json:"no_telemetry,omitempty"`
	Environment    string   `json:"environment,omitempty"`
	NoSSHNoDelay   bool     `json:"no_ssh_nodelay,omitempty"`
	PermissionMode string   `json:"permission_mode,omitempty"`
	SandboxMode    string   `json:"sandbox_mode,omitempty"`
	SandboxNetwork bool     `json:"sandbox_network,omitempty"`
	SandboxRoots   []string `json:"sandbox_roots,omitempty"`
	// Theme and Language are the app's one Appearance and Language setting,
	// shared by the menu bar panel and the Desktop window (FEN-588). Language
	// is "system" (follow the Mac) or one of the panel's languages.
	Theme string `json:"theme"`
	// ThemeSet distinguishes an explicit Appearance choice from the menu bar's
	// system default. Desktop uses its own dark default until ThemeSet is true.
	ThemeSet    bool   `json:"theme_set"`
	Language    string `json:"language"`
	Initialized bool   `json:"initialized"`
	// SharedAppearance records that the Desktop window's own theme and
	// language (desktop-settings.json, before FEN-588) were moved here.
	SharedAppearance bool   `json:"shared_appearance,omitempty"`
	PredictiveEcho   string `json:"predictive_echo,omitempty"`
	// The Agents view's Get started card: hidden by the user, or finished.
	GetStartedHidden bool `json:"get_started_hidden,omitempty"`
	GetStartedDone   bool `json:"get_started_done,omitempty"`
	// OnboardingRuntimes is the cloud computer, per Runta environment, that
	// Get started and the per-agent cloud confirmations belong to. A different
	// computer is a new installation: onboarding starts over (FEN-1264).
	OnboardingRuntimes map[string]string `json:"onboarding_runtimes,omitempty"`
	// FennecDesktop starts the Fennec Desktop window (Contents/MacOS/fennec-desktop)
	// when the bundle carries it. Off by default for new installs (FEN-320);
	// upgrades from pre-FEN-171 configs that explicitly set fennec_terminal=true
	// preserve that opt-in until fennec_desktop is explicitly saved.
	FennecDesktop bool `json:"fennec_desktop,omitempty"`
	// Fenbase enables the experimental Fenbase developer feature in the daemon.
	// Off by default; persisted locally in settings.json (FEN-1323).
	Fenbase bool `json:"fenbase,omitempty"`
	// ControllerOnly skips starting the local SSH connector so runtime agents
	// cannot exec, sftp or port-forward back to this device.
	ControllerOnly bool `json:"controller_only,omitempty"`
	// AgentsWrapped is retained for older preference files; NoAgentsWrapped
	// persists turning the menu bar entry off in Settings (on by default).
	// WrappedReadConsent remembers its required consent to read local logs.
	// WrappedSeen is what older panels saved on opening Wrapped; the gift icon
	// no longer reads it (see WrappedGenerated).
	// Asking agents is never remembered.
	AgentsWrapped      bool `json:"agents_wrapped,omitempty"`
	NoAgentsWrapped    bool `json:"no_agents_wrapped,omitempty"`
	WrappedReadConsent bool `json:"wrapped_read_consent,omitempty"`
	WrappedSeen        bool `json:"wrapped_seen,omitempty"`
	// WrappedGenerated stays true once a Wrapped page was generated, even
	// after its ready record is cleared, so the gift icon keeps its line style.
	WrappedGenerated bool `json:"wrapped_generated,omitempty"`
	// WrappedLastOutput is the page of the last Wrapped that was generated and
	// opened, and WrappedGeneratedAt (RFC 3339) when. The panel shows "ready"
	// from them. Only the Wrapped runner writes them (setWrappedOutput); they
	// are not settings.set keys.
	WrappedLastOutput  string `json:"wrapped_last_output,omitempty"`
	WrappedGeneratedAt string `json:"wrapped_generated_at,omitempty"`
}

func (p desktopPreferences) magpieFor(agent string) bool {
	return p.Magpie && !agentcmd.NativeOnly(agent) && !slices.Contains(p.MagpieOffAgents, agent)
}

// sameMagpie reports whether p and q route every agent the same way.
func (p desktopPreferences) sameMagpie(q desktopPreferences) bool {
	return p.Magpie == q.Magpie && (!p.Magpie || slices.Equal(p.MagpieOffAgents, q.MagpieOffAgents))
}

// nativeAgents lists the agents in ids that bypass Magpie while it is on.
func (p desktopPreferences) nativeAgents(ids []string) []string {
	var native []string
	for _, id := range ids {
		if p.Magpie && !agentcmd.NativeOnly(id) && !p.magpieFor(id) {
			native = append(native, id)
		}
	}
	return native
}

func effectivePermissionPreset(prefs desktopPreferences) string {
	if prefs.PermissionMode != "" {
		return sandbox.NormalizePreset(prefs.PermissionMode)
	}
	if prefs.SandboxMode != "" {
		return sandbox.NormalizePreset(prefs.SandboxMode)
	}
	return sandbox.PresetAuto
}

func effectiveSandboxPolicy(home string, prefs desktopPreferences) sandbox.Policy {
	seen := map[string]bool{}
	roots := []string{}
	for _, r := range prefs.SandboxRoots {
		if norm, err := sandbox.NormalizeRoots([]string{r}); err == nil && len(norm) == 1 && !seen[norm[0]] {
			seen[norm[0]] = true
			roots = append(roots, norm[0])
		}
	}
	if regs, err := syncengine.ListProjects(filepath.Join(home, ".config/fennec/projects")); err == nil {
		for _, reg := range regs {
			if norm, err := sandbox.NormalizeRoots([]string{reg.Root}); err == nil && len(norm) == 1 && !seen[norm[0]] {
				seen[norm[0]] = true
				roots = append(roots, norm[0])
			}
		}
	}
	sort.Strings(roots)
	return sandbox.PolicyForPreset(effectivePermissionPreset(prefs), roots)
}

func newDesktopSettings(home string) *desktopSettings {
	return newDesktopSettingsWithMagpie(home, func() bool { return installedMagpie(home, "/Applications", agent.ExecutableSearchPath(home)) })
}
func newDesktopSettingsWithMagpie(home string, installed func() bool) *desktopSettings {
	settings := &desktopSettings{path: filepath.Join(home, ".config/fennec/settings.json"), value: desktopPreferences{Theme: "system", Language: "system"}, changed: make(chan struct{})}
	if _, err := os.Lstat(settings.path); os.IsNotExist(err) {
		// The menu bar follows the system and Desktop starts dark until an
		// Appearance choice is saved; both follow the system language.
		settings.value.Language, settings.value.SharedAppearance = "system", true
		settings.value.Magpie = installed()
		// Publish complete defaults once, without replacing a concurrent explicit choice.
		_ = initializeDesktopPreferences(settings.path, settings.value)
	}
	if raw, err := os.ReadFile(settings.path); err == nil {
		value := desktopPreferences{Theme: "system", Language: "system"}
		if json.Unmarshal(raw, &value) == nil && validDesktop(value) {
			// Every settings file from before FEN-793 already contains the
			// persisted theme; only newly initialized defaults leave it unset.
			var saved struct {
				ThemeSet *bool `json:"theme_set"`
			}
			if json.Unmarshal(raw, &saved) == nil && saved.ThemeSet == nil {
				value.ThemeSet = true
			}
			if !value.FennecDesktop {
				var legacy struct {
					FennecDesktop  *bool `json:"fennec_desktop"`
					FennecTerminal *bool `json:"fennec_terminal"`
				}
				if json.Unmarshal(raw, &legacy) == nil && legacy.FennecDesktop == nil && legacy.FennecTerminal != nil && *legacy.FennecTerminal {
					value.FennecDesktop = true
				}
			}
			settings.value = value
		}
	}
	// Magpie has no switch (FEN-843): it serves every agent wherever it is
	// installed, and saved opt-outs are dropped. Without Magpie the computer
	// keeps its own accounts, as before FEN-843; cloud preparation must not
	// require Magpie (FEN-828).
	if want := installed(); settings.value.Magpie != want || len(settings.value.MagpieOffAgents) != 0 {
		settings.value.Magpie = want
		settings.value.MagpieOffAgents = nil
		settings.value.Revision++
		_ = writePublicJSON(settings.path, settings.value)
	}
	return settings
}
func installedMagpie(home, applications, searchPath string) bool {
	var candidates []string
	for _, root := range []string{applications, filepath.Join(home, "Applications")} {
		for _, name := range []string{"Magpie.app", "magpie.app"} {
			candidates = append(candidates, filepath.Join(root, name, "Contents/MacOS/magpie"), filepath.Join(root, name, "Contents/MacOS/Magpie"))
		}
	}
	for _, dir := range filepath.SplitList(searchPath) {
		if filepath.IsAbs(dir) {
			candidates = append(candidates, filepath.Join(dir, "magpie"))
		}
	}
	for _, path := range candidates {
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode()&0111 != 0 {
			return true
		}
	}
	return false
}
func initializeDesktopPreferences(path string, value desktopPreferences) error {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(filepath.Dir(path), ".settings-initial-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	data, _ := json.Marshal(value)
	if _, err = file.Write(data); err != nil {
		file.Close()
		return err
	}
	if err = file.Close(); err != nil {
		return err
	}
	err = os.Link(file.Name(), path)
	if os.IsExist(err) {
		return nil
	}
	return err
}
func validDesktop(value desktopPreferences) bool {
	if len(value.MagpieOffAgents) > 32 || len(value.DisabledAgents) > 32 || len(value.CloudEnableConfirmedAgents) > 32 {
		return false
	}
	if len(value.UpdateSkip) > 64 || strings.ContainsAny(value.UpdateSkip, "\x00\r\n ") {
		return false
	}
	if !sandbox.ValidMode(value.SandboxMode) || len(value.SandboxRoots) > 64 {
		return false
	}
	if !sandbox.ValidPreset(value.PermissionMode) {
		return false
	}
	if _, err := sandbox.NormalizeRoots(value.SandboxRoots); err != nil {
		return false
	}
	if value.Environment != "" {
		if _, err := runta.ResolveEnvironment(value.Environment); err != nil {
			return false
		}
	}
	return map[string]bool{"system": true, "light": true, "dark": true}[value.Theme] && validAppLanguage(value.Language)
}

// validAppLanguage: "system" or a language the panel is translated into.
func validAppLanguage(language string) bool {
	return map[string]bool{"system": true, "zh-CN": true, "zh-TW": true, "en-US": true, "en-GB": true, "ja": true, "ko": true}[language]
}

// shareAppearance moves the Desktop window's own Appearance and Language
// (desktop-settings.json before FEN-588) into these settings once. Where the
// two differed, the Desktop window's choice wins; without a Desktop file the
// menu bar's choice stays.
func (s *desktopSettings) shareAppearance(home string) error {
	s.changes.Lock()
	defer s.changes.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.value.SharedAppearance {
		return nil
	}
	next := s.value
	var window struct {
		Theme    string `json:"theme"`
		Language string `json:"language"`
	}
	if raw, err := os.ReadFile(filepath.Join(home, ".config/fennec/desktop-settings.json")); err == nil && json.Unmarshal(raw, &window) == nil {
		if window.Theme == "system" || window.Theme == "light" || window.Theme == "dark" {
			next.Theme = window.Theme
			next.ThemeSet = true
		}
		if validAppLanguage(window.Language) {
			next.Language = window.Language
		}
	}
	next.SharedAppearance = true
	next.Revision++
	if err := writePublicJSON(s.path, next); err != nil {
		return err
	}
	s.value = next
	s.notifyLocked()
	return nil
}

// setWrappedOutput records the last generated Wrapped page and when it was
// made; an empty path clears the record.
func (s *desktopSettings) setWrappedOutput(path, generatedAt string) error {
	s.changes.Lock()
	defer s.changes.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.value.WrappedLastOutput == path && s.value.WrappedGeneratedAt == generatedAt && (path == "" || s.value.WrappedGenerated) {
		return nil
	}
	next := s.value
	next.WrappedLastOutput, next.WrappedGeneratedAt = path, generatedAt
	next.WrappedGenerated = next.WrappedGenerated || path != ""
	next.Revision++
	if err := writePublicJSON(s.path, next); err != nil {
		return err
	}
	s.value = next
	s.notifyLocked()
	return nil
}

// wrappedOutput is the recorded last Wrapped page and its time.
func (s *desktopSettings) wrappedOutput() (path, generatedAt string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.value.WrappedLastOutput, s.value.WrappedGeneratedAt
}

// notifyLocked wakes everyone waiting in changes. Callers hold s.mu.
func (s *desktopSettings) notifyLocked() {
	if s.changed != nil {
		close(s.changed)
	}
	s.changed = make(chan struct{})
}

// watch returns a channel closed at the next saved change.
func (s *desktopSettings) watch() <-chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.changed == nil {
		s.changed = make(chan struct{})
	}
	return s.changed
}
func (s *desktopSettings) setAgentDisabled(id string, disabled bool) {
	if s == nil || id == "" {
		return
	}
	s.changes.Lock()
	defer s.changes.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.value
	list := slices.DeleteFunc(slices.Clone(next.DisabledAgents), func(other string) bool { return other == id })
	if disabled {
		list = append(list, id)
	}
	if len(list) == 0 {
		list = nil
	}
	if slices.Equal(next.DisabledAgents, list) {
		return
	}
	next.DisabledAgents = list
	next.Revision++
	if writePrivateJSON(s.path, next) == nil {
		s.value = next
		close(s.changed)
		s.changed = make(chan struct{})
	}
}
func (s *desktopSettings) markAgentCloudConfirmed(id string) {
	if s == nil || id == "" {
		return
	}
	s.changes.Lock()
	defer s.changes.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.value
	if slices.Contains(next.CloudEnableConfirmedAgents, id) {
		return
	}
	next.CloudEnableConfirmedAgents = append(slices.Clone(next.CloudEnableConfirmedAgents), id)
	next.Revision++
	if writePrivateJSON(s.path, next) == nil {
		s.value = next
		close(s.changed)
		s.changed = make(chan struct{})
	}
}

// bindOnboardingRuntime records the cloud computer onboarding belongs to.
// It reports true when it replaced another computer and reset onboarding:
// Get started shows again and every agent needs its confirmation again. The
// first computer an upgraded install records is not a replacement.
func (s *desktopSettings) bindOnboardingRuntime(environment, runtimeID string) bool {
	if s == nil || runtimeID == "" {
		return false
	}
	s.changes.Lock()
	defer s.changes.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	next := s.value
	previous := next.OnboardingRuntimes[environment]
	if previous == runtimeID {
		return false
	}
	runtimes := make(map[string]string, len(next.OnboardingRuntimes)+1)
	for name, id := range next.OnboardingRuntimes {
		runtimes[name] = id
	}
	runtimes[environment] = runtimeID
	next.OnboardingRuntimes = runtimes
	replaced := previous != ""
	if replaced {
		next.GetStartedDone = false
		next.GetStartedHidden = false
		next.CloudEnableConfirmedAgents = nil
	}
	next.Revision++
	if writePrivateJSON(s.path, next) != nil {
		return false
	}
	s.value = next
	close(s.changed)
	s.changed = make(chan struct{})
	return replaced
}
func (s *desktopSettings) snapshot() any { s.mu.Lock(); defer s.mu.Unlock(); return s.value }

func (s *desktopSettings) fenbaseEnabled() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.value.Fenbase
}

func (s *desktopSettings) controllerOnlyEnabled() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.value.ControllerOnly
}

func controllerOnlyFromHome(home string) bool {
	if home == "" {
		return false
	}
	raw, err := os.ReadFile(filepath.Join(home, ".config/fennec/settings.json"))
	if err != nil {
		return false
	}
	var prefs struct {
		ControllerOnly bool `json:"controller_only"`
	}
	return json.Unmarshal(raw, &prefs) == nil && prefs.ControllerOnly
}

// Keep persistence and reconciliation ordering consistent for concurrent clients.
// Otherwise two writers can both observe the old mode and the second can skip
// reconciliation even though it reverses the first writer's choice.
func (s *desktopSettings) update(ctx context.Context, raw json.RawMessage, changed func() error) (any, error) {
	s.changes.Lock()
	defer s.changes.Unlock()
	prev := s.snapshot().(desktopPreferences)
	value, err := s.set(false)(ctx, raw)
	if err != nil {
		return nil, err
	}
	next := value.(desktopPreferences)
	if changed != nil && (prev.Magpie != next.Magpie || (next.Magpie && !slices.Equal(prev.MagpieOffAgents, next.MagpieOffAgents)) || prev.Environment != next.Environment || prev.NoSSHNoDelay != next.NoSSHNoDelay) {
		if err := changed(); err != nil {
			return nil, err
		}
	}
	return value, nil
}
func (s *desktopSettings) set(importing bool) control.Handler {
	return func(ctx context.Context, raw json.RawMessage) (any, error) {
		var request struct {
			ExpectedRevision *uint64 `json:"expected_revision"`
			Magpie           *bool   `json:"magpie"`
			MagpieAgent      *struct {
				Agent   string `json:"agent"`
				Enabled bool   `json:"enabled"`
			} `json:"magpie_agent"`
			AutoUpdate       *bool           `json:"auto_update"`
			NoAutoUpdate     *bool           `json:"no_auto_update"`
			UpdateSkip       *string         `json:"update_skip"`
			Telemetry        *bool           `json:"telemetry"`
			Environment      *string         `json:"environment"`
			SSHNoDelay       *bool           `json:"ssh_nodelay"`
			NoSSHNoDelay     *bool           `json:"no_ssh_nodelay"`
			PermissionMode   *string         `json:"permission_mode"`
			SandboxMode      *string         `json:"sandbox_mode"`
			SandboxNetwork   *bool           `json:"sandbox_network"`
			SandboxRoots     json.RawMessage `json:"sandbox_roots"`
			Theme            *string         `json:"theme"`
			Language         *string         `json:"language"`
			PredictiveEcho   *string         `json:"predictive_echo"`
			GetStartedHidden *bool           `json:"get_started_hidden"`
			GetStartedDone   *bool           `json:"get_started_done"`
			FennecDesktop    *bool           `json:"fennec_desktop"`
			Fenbase          *bool           `json:"fenbase"`
			ControllerOnly   *bool           `json:"controller_only"`
			AgentsWrapped    *bool           `json:"agents_wrapped"`
			WrappedConsent   *bool           `json:"wrapped_read_consent"`
			WrappedSeen      *bool           `json:"wrapped_seen"`
		}
		if json.Unmarshal(raw, &request) != nil {
			return nil, &control.Fault{Code: "invalid_params", Message: "Invalid settings"}
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if request.ExpectedRevision != nil && *request.ExpectedRevision != s.value.Revision {
			return nil, &control.Fault{Code: "settings_changed", Message: "Settings changed", Retryable: false}
		}
		if importing && s.value.Initialized {
			return s.value, nil
		}
		next := s.value
		// Magpie follows its installation (newDesktopSettingsWithMagpie); a
		// client can't switch it.
		next.MagpieOffAgents = nil
		if request.MagpieAgent != nil && !importing {
			id := request.MagpieAgent.Agent
			if !slices.Contains(agent.CloudAgentIDs(), id) || agentcmd.NativeOnly(id) {
				return nil, &control.Fault{Code: "invalid_params", Message: "Unsupported agent"}
			}
		}
		if request.AutoUpdate != nil && !importing {
			next.NoAutoUpdate = !*request.AutoUpdate
		}
		if request.NoAutoUpdate != nil && !importing {
			next.NoAutoUpdate = *request.NoAutoUpdate
		}
		if request.Telemetry != nil && !importing {
			next.NoTelemetry = !*request.Telemetry
		}
		if request.UpdateSkip != nil && !importing {
			next.UpdateSkip = strings.TrimSpace(*request.UpdateSkip)
		}
		if request.Environment != nil && !importing {
			resolved, err := runta.ResolveEnvironment(*request.Environment)
			if err != nil {
				return nil, &control.Fault{Code: "invalid_params", Message: "Invalid Runta API endpoint"}
			}
			if resolved.Name == runta.EnvProduction {
				next.Environment = ""
			} else {
				next.Environment = resolved.Name
			}
		}
		if request.GetStartedHidden != nil && !importing {
			next.GetStartedHidden = *request.GetStartedHidden
		}
		if request.GetStartedDone != nil && !importing {
			// Completion records a successful first use, not current cloud readiness.
			next.GetStartedDone = next.GetStartedDone || *request.GetStartedDone
		}
		if request.AgentsWrapped != nil && !importing {
			next.AgentsWrapped = *request.AgentsWrapped
			next.NoAgentsWrapped = !*request.AgentsWrapped
		}
		if request.WrappedConsent != nil && !importing {
			next.WrappedReadConsent = *request.WrappedConsent
		}
		if request.WrappedSeen != nil && !importing {
			next.WrappedSeen = next.WrappedSeen || *request.WrappedSeen
		}
		if request.FennecDesktop != nil && !importing {
			next.FennecDesktop = *request.FennecDesktop
		}
		if request.Fenbase != nil && !importing {
			next.Fenbase = *request.Fenbase
		}
		if request.ControllerOnly != nil && !importing {
			next.ControllerOnly = *request.ControllerOnly
		}
		if request.SSHNoDelay != nil && !importing {
			next.NoSSHNoDelay = !*request.SSHNoDelay
		}
		if request.NoSSHNoDelay != nil && !importing {
			next.NoSSHNoDelay = *request.NoSSHNoDelay
		}
		if request.PermissionMode != nil && !importing {
			rawPreset := strings.TrimSpace(strings.ToLower(*request.PermissionMode))
			if !sandbox.ValidPreset(rawPreset) {
				return nil, &control.Fault{Code: "invalid_params", Message: "Unsupported permission mode"}
			}
			preset := sandbox.NormalizePreset(rawPreset)
			next.PermissionMode = preset
			mapped := sandbox.PolicyForPreset(preset, nil)
			next.SandboxMode = mapped.Mode
			next.SandboxNetwork = mapped.Network
		}
		if request.SandboxMode != nil && !importing {
			rawMode := strings.TrimSpace(strings.ToLower(*request.SandboxMode))
			if !sandbox.ValidPreset(rawMode) {
				return nil, &control.Fault{Code: "invalid_params", Message: "Unsupported sandbox mode"}
			}
			preset := sandbox.NormalizePreset(rawMode)
			next.PermissionMode = preset
			mapped := sandbox.PolicyForPreset(preset, nil)
			next.SandboxMode = mapped.Mode
			next.SandboxNetwork = mapped.Network
		}
		if request.SandboxNetwork != nil && !importing {
			next.SandboxNetwork = *request.SandboxNetwork
		}
		if len(request.SandboxRoots) > 0 && !importing {
			var rawRoots []string
			if string(request.SandboxRoots) != "null" && json.Unmarshal(request.SandboxRoots, &rawRoots) != nil {
				return nil, &control.Fault{Code: "invalid_params", Message: "Invalid sandbox roots"}
			}
			normalized, err := sandbox.NormalizeRoots(rawRoots)
			if err != nil {
				return nil, &control.Fault{Code: "invalid_params", Message: err.Error()}
			}
			next.SandboxRoots = normalized
		}
		if request.Theme != nil {
			next.Theme = *request.Theme
			next.ThemeSet = true
		}
		if request.Language != nil {
			next.Language = *request.Language
		}
		if request.PredictiveEcho != nil && !importing {
			value := strings.TrimSpace(strings.ToLower(*request.PredictiveEcho))
			if value == "adaptive" {
				value = ""
			}
			if value != "" && value != "always" && value != "off" {
				return nil, &control.Fault{Code: "invalid_params", Message: "Unsupported predictive echo mode"}
			}
			next.PredictiveEcho = value
		}
		next.Initialized = true
		if !validDesktop(next) {
			return nil, &control.Fault{Code: "invalid_params", Message: "Unsupported theme or language"}
		}
		if reflect.DeepEqual(next, s.value) {
			return s.value, nil
		}
		if next.Revision == ^uint64(0) {
			return nil, fmt.Errorf("settings revision exhausted")
		}
		next.Revision++
		if err := writePublicJSON(s.path, next); err != nil {
			return nil, err
		}
		s.value = next
		if request.Telemetry != nil && !importing {
			telemetry.Reload()
		}
		if request.Environment != nil && !importing {
			if resolved, err := runta.ResolveEnvironment(next.Environment); err == nil {
				telemetry.SetEnv(resolved.API)
			}
		}
		s.notifyLocked()
		return next, nil
	}
}

var loginItemInitMu sync.Mutex

// initializeDefaultLoginItem registers Fennec as a login item once, when the
// user first switches an agent's run location to the cloud computer (FEN-1206).
// Installs that already registered or explicitly opted out (initialized == true)
// stay unchanged.
func initializeDefaultLoginItem(ctx context.Context) (any, error) {
	loginItemInitMu.Lock()
	defer loginItemInitMu.Unlock()
	value, err := platformLoginItem(ctx, "status")
	if err != nil {
		return nil, err
	}
	state, _ := value.(map[string]any)
	if state["supported"] == true && state["initialized"] != true {
		if state["enabled"] == true {
			return platformLoginItem(ctx, "mark-initialized")
		}
		return platformLoginItem(ctx, "on")
	}
	return value, nil
}

func platformLoginItem(ctx context.Context, operation string) (any, error) {
	binary, err := os.Executable()
	if err != nil {
		return nil, err
	}
	command := exec.CommandContext(ctx, filepath.Join(filepath.Dir(binary), "Fennec"), "--platform-login-item", operation)
	raw, err := command.Output()
	if err != nil {
		return nil, fmt.Errorf("login item platform operation failed")
	}
	var result map[string]any
	if len(raw) > 65536 || json.Unmarshal(raw, &result) != nil {
		return nil, fmt.Errorf("invalid platform response")
	}
	if result["error"] == true {
		return nil, &control.Fault{Code: "login_item_failed", Message: "Unable to update login item; check macOS Login Items"}
	}
	return result, nil
}
