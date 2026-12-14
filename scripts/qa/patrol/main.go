package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

var scenes = []string{
	"Fresh Mac: website download, installation, menu bar sign-in and onboarding",
	"First project and first request in Fennec Desktop",
	"Request lifecycle: dispatch, progress, review and Mark done",
	"Message forms, other input, paste and file drag-and-drop",
	"Project switching and long channel history scrolling",
	"Settings, English/Chinese language and appearance",
	"Usages, subscriptions and quotas",
	"Recovery after network interruption and sleep",
	"Menu bar Computers and cloud computer screen",
	"Notifications, sounds and unread state",
	"Keyboard navigation and shortcuts",
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	state := os.Getenv("FENNEC_TRIGGER_STATE")
	if state == "" {
		state = "."
	}
	if len(args) == 2 && args[0] == "health" {
		fmt.Println(health(args[1]))
		return nil
	}
	if len(args) == 2 && args[0] == "record-auth" {
		return recordAuth(state, args[1])
	}
	if len(args) != 0 {
		return fmt.Errorf("usage: patrol [health <installed-fen> | record-auth healthy|reauth_required|unavailable]")
	}
	if err := os.MkdirAll(state, 0700); err != nil {
		return err
	}
	path := filepath.Join(state, "idx")
	raw, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	index := 0
	if err == nil {
		index, err = strconv.Atoi(strings.TrimSpace(string(raw)))
		if err != nil || index < 0 {
			return fmt.Errorf("invalid inspection scene index")
		}
	}
	index %= len(scenes)
	stamp := time.Now().In(time.FixedZone("Asia/Singapore", 8*60*60)).Format("2006-01-02-15")
	message := instructions(index)
	message += " Before resolving this inspection, append exactly one structured result on Jarvis with ~/.local/bin/fennec-patrol-record (JSON on stdin), following scripts/qa/README.md. Use this thread as the unique run ID and scene " + []string{"install-onboarding", "first-project-request", "request-lifecycle", "forms-files", "project-history", "settings-language-appearance", "usages-quotas", "network-sleep-recovery", "menubar-computers", "notifications-unread", "keyboard-navigation"}[index] + ". Record the inspected version and original outcome, not the outcome after fixing it. Login, capacity or infrastructure blockers without a live product defect are blocked, never fail or pass; fixtures/code review cannot establish a pass. If Jarvis is unreachable, retain the JSON in the thread and keep the request working until the append succeeds."
	if err := os.WriteFile(path+".next", []byte(strconv.Itoa((index+1)%len(scenes))), 0600); err != nil {
		return err
	}
	if err := os.Rename(path+".next", path); err != nil {
		return err
	}
	if err := json.NewEncoder(os.Stdout).Encode(map[string]any{
		"fire":     stamp + " (UTC+8) UX inspection: " + scenes[index],
		"key":      "e2e-" + stamp,
		"failures": []string{message},
	}); err != nil {
		return err
	}
	fmt.Println("NEXT 1h")
	return nil
}

func instructions(index int) string {
	common := "Inspect on Jarvis only with a dedicated test account, an independent test machine and an independent cloud computer (never share the user's production cloud computer, routing owner identity, settings, or MacBook; keep ~/.config/fennec/test-mode or FENNEC_TEST_MODE=1 set). Integration alone is not account isolation. Never ask the user to approve a test login, including Integration. The owner agent restores the dedicated test account through its protected test credentials; report the exact missing permission if that is unavailable. Before authenticated coverage verify the expected test user ID, Integration environment and selected isolated-v1 runtime against the knowledge record. Read FEN-686, FEN-697, and daily-e2e-inspection knowledge first. Follow scripts/qa/README.md. Use the latest stable release, record its version, and compare earlier findings. "
	if index == 0 {
		return common + "Use a disposable VM for " + scenes[index] + ". Never use or reset fennec-patrol for installation or sign-out tests. If the device-code step is not approved, record login as skipped, do not request another code, and continue signed-out checks."
	}
	return common + "For " + scenes[index] + ", acquire ~/.local/bin/fennec-test-slot with --slot vm --persistent and this thread as --holder. This resumes fennec-patrol, never a clean clone. At the start run the installed fennec-patrol health command against the installed fen, then record-auth on the cloud routine state. Only healthy allows authenticated scenarios. If reauth_required, record blocked coverage; only notify_owner:true permits asking the owner agent to coordinate one reauthorization. Never start account.login or send a device code from an hourly inspection. unavailable means infrastructure/network trouble, not expired login. Release the slot at the end, preserving its disk and keychain. Never sign out, delete credentials, clone the authenticated VM, join Tailscale, change primary worker, overwrite user routing, or connect to the user's production cloud computer. Use a clearly named QA project; do not modify real work."
}

func health(fen string) string {
	profile, profileErr := exec.Command(fen, "control", "account.profile").Output()
	raw, err := exec.Command(fen, "control", "account.status").Output()
	if err != nil {
		return "unavailable"
	}
	var status struct {
		Status string `json:"status"`
		Error  string `json:"error"`
	}
	if json.Unmarshal(raw, &status) != nil {
		return "unavailable"
	}
	if status.Status == "signed_out" {
		if status.Error == "credentials_unavailable" {
			return "unavailable"
		}
		return "reauth_required"
	}
	var identity struct {
		UserID string `json:"user_id"`
	}
	if profileErr != nil || json.Unmarshal(profile, &identity) != nil || identity.UserID == "" || status.Status != "authorized" {
		return "unavailable"
	}
	return "healthy"
}

func recordAuth(state, status string) error {
	if status != "healthy" && status != "reauth_required" && status != "unavailable" {
		return fmt.Errorf("invalid health result")
	}
	if err := os.MkdirAll(state, 0700); err != nil {
		return err
	}
	path := filepath.Join(state, "reauth-needed")
	notify := false
	if status == "reauth_required" {
		file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if err != nil && !os.IsExist(err) {
			return err
		}
		if err == nil {
			file.Close()
			notify = true
		}
	} else if status == "healthy" {
		if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return json.NewEncoder(os.Stdout).Encode(map[string]any{"health": status, "notify_owner": notify})
}
