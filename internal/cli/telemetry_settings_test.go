package cli

import (
	"context"
	"encoding/json"
	"fennec/internal/telemetry"
	"testing"
)

func TestTelemetrySettingsRefreshAfterPersistence(t *testing.T) {
	home := t.TempDir()
	t.Setenv("FENNEC_TELEMETRY", "")
	t.Setenv("DO_NOT_TRACK", "")
	settings := newDesktopSettings(home)
	telemetry.Configure(telemetry.Options{Home: home})
	t.Cleanup(func() { telemetry.Configure(telemetry.Options{}) })
	if !telemetry.Enabled() {
		t.Fatal("telemetry should initially be enabled")
	}
	for _, enabled := range []bool{false, true, false} {
		raw, _ := json.Marshal(map[string]bool{"telemetry": enabled})
		if _, err := settings.update(context.Background(), raw, nil); err != nil {
			t.Fatal(err)
		}
		if telemetry.Enabled() != enabled || telemetry.Current().Enabled != enabled {
			t.Fatalf("cached telemetry did not follow saved setting %v", enabled)
		}
	}
	if _, err := settings.update(context.Background(), json.RawMessage(`{"telemetry":true,"theme":"invalid"}`), nil); err == nil {
		t.Fatal("invalid settings accepted")
	}
	if telemetry.Enabled() {
		t.Fatal("failed save changed telemetry")
	}
}
