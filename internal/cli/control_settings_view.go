package cli

import (
	"os"
	"runtime"

	"fennec/internal/audit"
	"fennec/internal/runta"
	"fennec/internal/telemetry"
)

// wrappedGOOS is the OS name that gates Wrapped; tests override it. Local agent
// history only exists on the macOS desktop, so every other OS reports it off.
var wrappedGOOS = runtime.GOOS

// This is the settings projection shared by state.get and settings.get/set.
func desktopSettingsResponse(home string, prefs desktopPreferences, summary audit.Summary) map[string]any {
	env := runta.ActiveEnvironment(home)
	policy := effectiveSandboxPolicy(home, prefs)
	roots := prefs.SandboxRoots
	if roots == nil {
		roots = []string{}
	}
	return map[string]any{
		"revision": prefs.Revision, "magpie": prefs.Magpie, "magpie_off_agents": magpieOffAgents(prefs), "disabled_agents": disabledAgents(prefs),
		"cloud_enable_confirmed_agents": nonNilStrings(prefs.CloudEnableConfirmedAgents),
		"no_auto_update":                prefs.NoAutoUpdate, "update_skip": prefs.UpdateSkip,
		"telemetry": !prefs.NoTelemetry && telemetry.SettingEnabled(home), "telemetry_forced_off": !telemetry.SettingEnabled(""),
		"telemetry_install_id": telemetry.InstallID(home),
		"environment":          env.Name, "api_endpoint": env.API, "dashboard_url": env.Dashboard, "ssh_host": env.SSHHost,
		"ssh_nodelay": !prefs.NoSSHNoDelay, "no_ssh_nodelay": prefs.NoSSHNoDelay,
		"permission_mode": effectivePermissionPreset(prefs), "sandbox_mode": policy.Mode, "sandbox_network": policy.Network,
		"sandbox_roots": roots, "effective_sandbox_roots": policy.WritableRoots, "audit_summary": summary,
		"theme": prefs.Theme, "theme_set": prefs.ThemeSet, "language": prefs.Language, "initialized": prefs.Initialized,
		"get_started_done": prefs.GetStartedDone, "get_started_hidden": prefs.GetStartedHidden,
		"onboarding_runtime_id": prefs.OnboardingRuntimes[env.Name],
		"fennec_desktop":        prefs.FennecDesktop,
		"fenbase":               prefs.Fenbase,
		"controller_only":       prefs.ControllerOnly,
		"fenbase_hosted_create": prefs.Fenbase && fenbaseHostedCreateEnabled,
		"agents_wrapped":        wrappedGOOS == "darwin" && !prefs.NoAgentsWrapped, "wrapped_read_consent": prefs.WrappedReadConsent,
		// wrapped_seen turns the gift icon to its line style: only a generated
		// page counts, never opening or consenting. A recorded page counts for
		// pages generated before WrappedGenerated existed.
		"wrapped_seen": prefs.WrappedGenerated || prefs.WrappedLastOutput != "",
		// askable_agents is live: hide the optional ask item when no CLI is here.
		// wrapped_ready is the last generated page, only while its file exists.
		"wrapped_ready":  wrappedReadyView(prefs.WrappedLastOutput, prefs.WrappedGeneratedAt),
		"askable_agents": anyAskableCLI(newWrappedPathResolver(home, os.Getenv).available),
	}
}

func nonNilStrings(list []string) []string {
	if list == nil {
		return []string{}
	}
	return list
}

func disabledAgents(prefs desktopPreferences) []string {
	if prefs.DisabledAgents == nil {
		return []string{}
	}
	return prefs.DisabledAgents
}

func magpieOffAgents(prefs desktopPreferences) []string {
	if prefs.MagpieOffAgents == nil {
		return []string{}
	}
	return prefs.MagpieOffAgents
}

// wrappedReadyView is the persisted ready record, or nil when there is none
// or its page is gone (the stale record is cleared by wrapped.refresh).
func wrappedReadyView(path, generatedAt string) any {
	if path == "" {
		return nil
	}
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	return map[string]string{"path": path, "generated_at": generatedAt}
}
