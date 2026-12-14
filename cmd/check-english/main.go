// check-english enforces English source/docs while retaining explicit Unicode
// fixtures and validating every static UI message reference against the catalog.
package main

import (
	"bytes"
	"errors"
	"fennec/internal/localization"
	"fmt"
	"go/scanner"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"
)

var fixtures = map[string]string{
	"scripts/thread-metrics.py":                            "patterns that match Chinese thread messages (FEN-815)",
	"internal/board/action_entry.go":                       "multilingual login intent detection (FEN-703)",
	"desktop/src/app/main_channel/forms_tests.rs":          "multilingual message form wrapping fixtures (FEN-556)",
	"ios/Fennec/Workspaces/MessageFormView.swift":          "debug-only multilingual message form wrapping fixture (FEN-556)",
	"ios/FennecUITests/MessageFormUITests.swift":           "localized form placeholder assertions (FEN-556)",
	"ios/FennecUITests/NewWorkspaceUITests.swift":          "localized new workspace menu assertions (FEN-622)",
	"ios/FennecUITests/WorkspaceHomeSupport.swift":         "localized Account and Sign out labels in the shared sign-out step (FEN-828)",
	"desktop/src/app/preview_focus_tests.rs":               "CJK text typed into the composer after previews close (FEN-867)",
	"ios/FennecUITests/UsagesUITests.swift":                "localized Usages and project menu assertions (FEN-940)",
	"desktop/src/terminal/drag_paths.rs":                   "upstream herdr-app multilingual path fixtures",
	"desktop/src/terminal.rs":                              "upstream herdr-app multilingual shaping fixtures",
	"desktop/src/vt.rs":                                    "upstream herdr-app multilingual terminal fixtures",
	"desktop/src/links.rs":                                 "upstream herdr-app multilingual file URL fixture",
	"desktop/src/app/thread_refs.rs":                       "Chinese list separators and unit words in request references",
	"internal/board/refs.go":                               "Chinese list separators and unit words in request references",
	"internal/board/mac_wait_text.go":                      "Mac wait notices sent to Chinese threads (FEN-830)",
	"internal/board/main_notices.go":                       "legacy collapsed review checklist stub in Chinese (FEN-1139)",
	"website/deploy/push.test.js":                          "Chinese push payload fixture (FEN-830)",
	"scripts/qa/ios-push.sh":                               "Chinese push sent in simulator acceptance (FEN-830)",
	"desktop/src/app/card_preview.rs":                      "multilingual request card preview fixtures",
	"ios/FennecTests/FennecTests.swift":                    "multilingual chat preview and Markdown fixtures",
	"ios/FennecUITests/ScreenTourUITests.swift":            "Unicode user-authored session titles in UI screenshots",
	"docs/agent-text-audit/probes/title_probe_test.go.txt": "the FEN-888 long Chinese failure line the title probe files",
	"scripts/tests/session-status.cjs":                     "Unicode user-authored session titles",
	"scripts/tests/terminal-bridge.cjs":                    "UTF-8 split across terminal frames",
	"internal/board/agenda_format.go":                      "the agenda's section titles in Chinese, which it writes and reads (FEN-484)",
	"internal/agents/owner/prompt.go":                      "Existing localized examples moved from the owner system prompt (FEN-525)",
	"desktop/src/mermaid.rs":                               "Chinese diagram labels in rendering tests (FEN-396)",
	"internal/proptest/proptest.go":                        "multilingual and multibyte pieces for generated property-test input",

	"cmd/check-english/main.go":                      "monitor terminology policy checks for zh-CN translations",
	"cmd/record-composer/scenarios.go":               "CJK IME typing recording scenarios",
	"internal/predict/pitui.go":                      "CJK closing punctuation set for line wrapping",
	"ios/FennecTests/RoutineTests.swift":             "localized zh-CN archived label assertion",
	"ios/FennecUITests/AccountDeletionUITests.swift": "localized zh-CN account deletion UI assertions",
	"ios/FennecUITests/TelemetryUITests.swift":       "localized zh-CN telemetry settings UI assertions",
}

// Only the explicit documentation selector may use native language labels in
// the English README. Other prose and developer documentation stay English.
var readmeLanguageLink = regexp.MustCompile(`<a href="docs/README_[A-Z_]+\.md" lang="[a-zA-Z-]+">[^<\r\n]*</a>`)

var localizedReadmes = map[string]bool{
	"docs/README_ZH.md":    true,
	"docs/README_ZH_TW.md": true,
	"docs/README_JA.md":    true,
	"docs/README_KO.md":    true,
	"docs/README_ES.md":    true,
	"docs/README_FR.md":    true,
	"docs/README_DE.md":    true,
	"docs/README_PT.md":    true,
	"docs/README_RU.md":    true,
}

func sourceLanguage(path string, data []byte) error {
	var failures []error
	// Vendored upstream source retains its original copy and Unicode tests.
	if strings.HasPrefix(path, "desktop/vendor/") || strings.HasPrefix(path, "ios/Vendor/") {
		return nil
	}
	if path == "native/macos/UI/translations.json" || localizedReadmes[path] || !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return nil
	}
	// Recorded terminal sessions (agents' screens, including Chinese typed
	// through an input method) for the predictive echo replay tests.
	if strings.HasPrefix(path, "internal/predict/testdata/traces/") {
		return nil
	}
	// Recorded agent diffs from the agent text ablation, kept byte for byte.
	if strings.HasPrefix(path, "docs/agent-text-audit/results/diffs/") {
		return nil
	}
	// The iPhone design mockup shows projects with user-written (Chinese)
	// request titles and messages as sample content.
	if path == "ios/DESIGN.html" {
		return nil
	}
	// Bilingual design mockup generator (FEN-1149) embeds zh/en sample copy in Python 3.12 f-strings.
	if path == "docs/design/fen-1149-plan-upsell/build.py" {
		return nil
	}
	if path == "README.md" {
		data = readmeLanguageLink.ReplaceAll(data, nil)
	}
	// String literals in Go tests are fixtures by construction; their code and
	// comments stay English.
	if fixtures[path] != "" || strings.HasSuffix(path, "_test.go") {
		if filepath.Ext(path) == ".go" {
			var s scanner.Scanner
			fset := token.NewFileSet()
			f := fset.AddFile(path, -1, len(data))
			s.Init(f, data, nil, scanner.ScanComments)
			for {
				pos, kind, literal := s.Scan()
				if kind == token.EOF {
					break
				}
				if kind != token.STRING && kind != token.CHAR && strings.IndexFunc(literal, localization.IsCJK) >= 0 {
					failures = append(failures, fmt.Errorf("%s: non-English code/comment outside a Unicode fixture (found %q); write it in English and keep Unicode only inside string literals of a _test.go file or of a file listed in fixtures in cmd/check-english/main.go", fset.Position(pos), cjkSnippet(literal)))
				}
			}
			return errors.Join(failures...)
		}
		// CJS and Swift fixtures may contain Unicode strings, but their code/comments remain English.
		for i := 0; i < len(data); i++ {
			if bytes.HasPrefix(data[i:], []byte("//")) || bytes.HasPrefix(data[i:], []byte("/*")) {
				end := len(data)
				if data[i+1] == '/' {
					if n := bytes.IndexByte(data[i:], '\n'); n >= 0 {
						end = i + n
					}
				} else if n := bytes.Index(data[i+2:], []byte("*/")); n >= 0 {
					end = i + 2 + n + 2
				}
				if strings.IndexFunc(string(data[i:end]), localization.IsCJK) >= 0 {
					failures = append(failures, fmt.Errorf("%s:%d: non-English fixture comment (found %q); comments stay English even in Unicode fixtures", path, bytes.Count(data[:i], []byte{'\n'})+1, cjkSnippet(string(data[i:end]))))
				}
				i = end - 1
				continue
			}
			if data[i] == '\'' || data[i] == '"' || data[i] == '`' {
				q := data[i]
				i++
				for i < len(data) {
					if data[i] == '\\' {
						i += 2
						continue
					}
					if data[i] == q {
						break
					}
					i++
				}
				continue
			}
			if data[i] >= utf8.RuneSelf {
				r, n := utf8.DecodeRune(data[i:])
				if localization.IsCJK(r) {
					failures = append(failures, fmt.Errorf("%s:%d: non-English code/comment outside a Unicode fixture (found %q); write it in English and keep Unicode only inside string literals of a _test.go file or of a file listed in fixtures in cmd/check-english/main.go", path, bytes.Count(data[:i], []byte{'\n'})+1, cjkSnippet(string(data[i:]))))
				}
				i += n - 1
			}
		}
		return errors.Join(failures...)
	}
	for index, line := range bytes.Split(data, []byte{'\n'}) {
		if strings.IndexFunc(string(line), localization.IsCJK) >= 0 {
			failures = append(failures, fmt.Errorf("%s:%d: move translated copy to native/macos/UI/translations.json under a stable English ID (dynamic WebView copy as [[i18n:ui.id]], static HTML as data-i18n, native as L10n.text), move a multilingual fixture into a _test.go string literal, or write source/documentation in English (found %q)", path, index+1, cjkSnippet(string(line))))
		}
	}
	failures = append(failures, escapedCJKStrings(path, data)...)
	return errors.Join(failures...)
}

func escapedCJKStrings(path string, data []byte) []error {
	ext := filepath.Ext(path)
	var failures []error
	if ext == ".go" {
		var s scanner.Scanner
		fset := token.NewFileSet()
		s.Init(fset.AddFile(path, -1, len(data)), data, nil, 0)
		for {
			pos, kind, literal := s.Scan()
			if kind == token.EOF {
				return failures
			}
			if (kind == token.STRING || kind == token.CHAR) && !strings.HasPrefix(literal, "`") {
				if snip := escapedCJKInLiteral(literal); snip != "" {
					failures = append(failures, fmt.Errorf("%s: move translated copy to native/macos/UI/translations.json instead of hiding it in Unicode escapes, or write source/documentation in English (found escaped %q)", fset.Position(pos), snip))
				}
			}
		}
	}
	isSwift := ext == ".swift"
	isJSTS := ext == ".js" || ext == ".cjs" || ext == ".mjs" || ext == ".ts" || ext == ".tsx" || ext == ".jsx"
	if !isSwift && !isJSTS {
		return nil
	}
	for i := 0; i < len(data); i++ {
		if bytes.HasPrefix(data[i:], []byte("//")) {
			if n := bytes.IndexByte(data[i:], '\n'); n >= 0 {
				i += n
				continue
			}
			break
		}
		if bytes.HasPrefix(data[i:], []byte("/*")) {
			if n := bytes.Index(data[i+2:], []byte("*/")); n >= 0 {
				i += n + 3
				continue
			}
			break
		}
		q := data[i]
		triple := isSwift && bytes.HasPrefix(data[i:], []byte(`"""`))
		if !triple && !((isSwift && q == '"') || (isJSTS && (q == '"' || q == '\'' || q == '`'))) {
			continue
		}
		start := i
		if triple {
			i += 3
		} else {
			i++
		}
		for i < len(data) {
			if data[i] == '\\' {
				i += 2
				continue
			}
			if triple && bytes.HasPrefix(data[i:], []byte(`"""`)) {
				i += 2
				break
			}
			if !triple && (data[i] == q || (q != '`' && data[i] == '\n')) {
				break
			}
			i++
		}
		if snip := escapedCJKInLiteral(string(data[start:min(i+1, len(data))])); snip != "" {
			failures = append(failures, fmt.Errorf("%s:%d: move translated copy to native/macos/UI/translations.json instead of hiding it in Unicode escapes, or write source/documentation in English (found escaped %q)", path, bytes.Count(data[:start], []byte{'\n'})+1, snip))
		}
	}
	return failures
}

func escapedCJKInLiteral(lit string) string {
	var b strings.Builder
	for i := 0; i < len(lit); {
		if lit[i] != '\\' || i+1 >= len(lit) {
			i++
			continue
		}
		hex, step := "", 2
		switch lit[i+1] {
		case 'u':
			if i+2 < len(lit) && lit[i+2] == '{' {
				if end := strings.IndexByte(lit[i+3:], '}'); end > 0 && end <= 8 {
					hex, step = lit[i+3:i+3+end], 4+end
				}
			} else if i+6 <= len(lit) {
				hex, step = lit[i+2:i+6], 6
			}
		case 'U':
			if i+10 <= len(lit) {
				hex, step = lit[i+2:i+10], 10
			}
		}
		if hex != "" {
			if v, err := strconv.ParseUint(hex, 16, 32); err == nil && localization.IsCJK(rune(v)) {
				b.WriteRune(rune(v))
			}
		}
		i += step
	}
	return cjkSnippet(b.String())
}

func cjkSnippet(s string) string {
	idx := strings.IndexFunc(s, localization.IsCJK)
	if idx < 0 {
		return ""
	}
	var b strings.Builder
	count := 0
	for _, r := range s[idx:] {
		if r == '\n' || r == '\r' || count >= 32 {
			break
		}
		if !localization.IsCJK(r) && count > 0 {
			break
		}
		b.WriteRune(r)
		count++
	}
	return b.String()
}

var referencePatterns = []*regexp.Regexp{
	regexp.MustCompile(`L10n\.text\("([a-zA-Z][a-zA-Z0-9_.]*)"`),
	regexp.MustCompile(`\[\[i18n:([a-zA-Z][a-zA-Z0-9_.]*)\]\]`),
	regexp.MustCompile(`data-i18n(?:-(?:aria-label|placeholder|title))?="([a-zA-Z][a-zA-Z0-9_.]*)"`),
	regexp.MustCompile(`setAttribute\(['"]data-i18n['"],\s*['"]([a-zA-Z][a-zA-Z0-9_.]*)['"]\)`),
	regexp.MustCompile(`text\("(installation\.[a-zA-Z0-9_.]+)"\)`),
}

var desktopReferencePattern = regexp.MustCompile(`(?:^|[^a-zA-Z0-9_.:])(?:t|tf)\("([a-zA-Z][a-zA-Z0-9_.]*)"`)

func references(path string, data []byte, c localization.Catalog) error {
	if strings.HasPrefix(path, "desktop/src/") && strings.HasSuffix(path, ".rs") {
		for _, line := range strings.Split(string(data), "\n") {
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "//") {
				continue
			}
			for _, m := range desktopReferencePattern.FindAllStringSubmatch(line, -1) {
				key := "desktop." + m[1]
				if _, ok := c.Messages[key]; !ok {
					return fmt.Errorf("%s: unknown localization key %s; add it to native/macos/UI/translations.json with an en-US fallback", path, key)
				}
			}
		}
		return nil
	}
	if !strings.HasPrefix(path, "native/macos/") && !strings.HasPrefix(path, "ios/Fennec/") {
		return nil
	}
	keys := []string{}
	for _, pattern := range referencePatterns {
		for _, m := range pattern.FindAllSubmatch(data, -1) {
			keys = append(keys, string(m[1]))
		}
	}
	if strings.HasSuffix(path, ".swift") {
		for _, key := range regexp.MustCompile(`"(permission\.[a-zA-Z0-9_.]+)"`).FindAllSubmatch(data, -1) {
			keys = append(keys, string(key[1]))
		}
	}
	for _, key := range keys {
		if _, ok := c.Messages[key]; !ok {
			return fmt.Errorf("%s: unknown localization key %s; add it to native/macos/UI/translations.json with an en-US fallback", path, key)
		}
	}
	return nil
}
func usageTranslations(c localization.Catalog) error {
	for key, row := range c.Messages {
		if key != "desktop.usages" && key != "desktop.no_usage" && !strings.HasPrefix(key, "desktop.usage_") {
			continue
		}
		en := strings.TrimSpace(row["en-US"])
		zh := strings.TrimSpace(row["zh-CN"])
		if en == "" {
			return fmt.Errorf("native/macos/UI/translations.json: %s missing en-US translation", key)
		}
		if zh == "" {
			return fmt.Errorf("native/macos/UI/translations.json: %s missing zh-CN translation", key)
		}
		if strings.IndexFunc(zh, localization.IsCJK) < 0 {
			return fmt.Errorf("native/macos/UI/translations.json: %s zh-CN translation %q is not localized", key, zh)
		}
	}
	return nil
}

var menubarRequiredLocales = []string{"en-US", "zh-CN", "zh-TW", "ja", "ko"}

func menubarTranslations(c localization.Catalog) error {
	keys := make([]string, 0, len(c.Messages))
	for key := range c.Messages {
		if strings.HasPrefix(key, "ui.") || strings.HasPrefix(key, "installation.") || strings.HasPrefix(key, "permission.") {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	var missing []string
	for _, key := range keys {
		row := c.Messages[key]
		for _, locale := range menubarRequiredLocales {
			if strings.TrimSpace(row[locale]) == "" {
				missing = append(missing, fmt.Sprintf("%s[%s]", key, locale))
			}
		}
	}
	if len(missing) > 0 {
		limit := len(missing)
		if limit > 10 {
			limit = 10
		}
		return fmt.Errorf("native/macos/UI/translations.json: missing menubar translations (%d): %s", len(missing), strings.Join(missing[:limit], ", "))
	}
	return nil
}

var routineWordPattern = regexp.MustCompile(`(?i)\broutines?\b`)

func monitorTranslations(c localization.Catalog) error {
	keys := make([]string, 0, len(c.Messages))
	for key := range c.Messages {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if key == "desktop.monitor_routines" {
			continue
		}
		row := c.Messages[key]
		for locale, value := range row {
			if routineWordPattern.MatchString(value) || strings.Contains(value, "\u4f8b\u884c") {
				return fmt.Errorf("native/macos/UI/translations.json: %s[%s] still uses legacy routine terminology: %q", key, locale, value)
			}
		}
	}
	if row, ok := c.Messages["desktop.ingestions"]; ok {
		if row["en-US"] != "Monitors" || row["zh-CN"] != "\u76d1\u63a7" {
			return fmt.Errorf("native/macos/UI/translations.json: desktop.ingestions must be Monitors / \u76d1\u63a7, got %q / %q", row["en-US"], row["zh-CN"])
		}
	}
	return nil
}

func run() error {
	var failures []error
	raw, err := os.ReadFile("native/macos/UI/translations.json")
	if err != nil {
		return err
	}
	catalog, err := localization.Decode(raw)
	if err != nil {
		return err
	}
	if err := usageTranslations(catalog); err != nil {
		failures = append(failures, err)
	}
	if err := menubarTranslations(catalog); err != nil {
		failures = append(failures, err)
	}
	if err := monitorTranslations(catalog); err != nil {
		failures = append(failures, err)
	}
	files, err := exec.Command("git", "ls-files", "-z", "--cached", "--others", "--exclude-standard").Output()
	if err != nil {
		return err
	}
	for _, path := range strings.Split(string(files), "\x00") {
		if path == "" {
			continue
		}
		info, err := os.Lstat(path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if !info.Mode().IsRegular() {
			continue
		}
		data, err := os.ReadFile(path)
		if err != nil {
			failures = append(failures, err)
			continue
		}
		if err = sourceLanguage(path, data); err != nil {
			failures = append(failures, err)
		}
		if err = references(path, data, catalog); err != nil {
			failures = append(failures, err)
		}
	}
	if len(failures) != 0 {
		return errors.Join(failures...)
	}
	fmt.Println("PASS English source/docs, localized README, explicit Unicode fixtures, and localization references")
	return nil
}
func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
