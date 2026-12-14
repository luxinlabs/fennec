package main

import (
	"bufio"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Budget defines one guarded iOS performance metric.
// P95 must stay within BudgetP95; median must not regress by >20% (and >Slack)
// over the baseline for two consecutive runs.
type Budget struct {
	Metric    string
	Category  string
	BudgetP95 float64
	Slack     float64
	Unit      string
	Label     string
}

var budgets = []Budget{
	// UI Operations
	{"ios.cold_start_ms", "UI", 3500, 250, "ms", "Cold start to interactive home"},
	{"ios.warm_start_ms", "UI", 1500, 150, "ms", "Warm start (background -> foreground)"},
	{"ios.post_login_first_screen_ms", "UI", 2000, 200, "ms", "Post-login to first screen"},
	{"ios.open_channel_cold_ms", "UI", 250, 25, "ms", "Open channel (cold cache)"},
	{"ios.open_channel_warm_ms", "UI", 200, 20, "ms", "Open channel (warm cache)"},
	{"ios.switch_project_ms", "UI", 200, 20, "ms", "Switch project"},
	{"ios.send_to_screen_ms", "UI", 200, 20, "ms", "Send message: tap to on-screen"},
	{"ios.send_to_server_ack_ms", "UI", 400, 30, "ms", "Send message: tap to server ack"},
	{"ios.keyboard_to_pixel_ms", "System input", 100, 10, "ms", "System keyboard to compositor glyph"},
	{"ios.return_to_pixel_ms", "System input", 200, 20, "ms", "System Return to compositor message"},
	{"ios.open_thread_ms", "UI", 250, 25, "ms", "Open thread detail"},
	{"ios.scroll_p95_frame_ms", "UI", 16.7, 3, "ms", "Scroll long channel: p95 frame time"},
	{"ios.scroll_worst_frame_ms", "UI", 50, 8, "ms", "Scroll long channel: worst frame time"},
	{"ios.scroll_hitch_ratio_pct", "UI", 10, 3, "%", "Scroll long channel: hitch frames (>16.7ms)"},
	{"ios.open_settings_ms", "UI", 200, 20, "ms", "Open Project Settings"},
	{"ios.form_submit_ms", "UI", 250, 25, "ms", "Inline form submit"},
	{"ios.foreground_refresh_ms", "UI", 250, 25, "ms", "Foreground return refresh"},

	// Network Requests (Normal)
	{"ios.net_project_list_ms", "Network", 100, 15, "ms", "Network: project list"},
	{"ios.net_channel_first_page_ms", "Network", 100, 15, "ms", "Network: channel first page (80 msgs)"},
	{"ios.net_channel_older_page_ms", "Network", 100, 15, "ms", "Network: channel older page (80 msgs)"},
	{"ios.net_thread_list_ms", "Network", 150, 20, "ms", "Network: thread list"},
	{"ios.net_thread_detail_ms", "Network", 100, 15, "ms", "Network: thread detail"},
	{"ios.net_send_message_ms", "Network", 150, 20, "ms", "Network: send message"},
	{"ios.net_status_change_ms", "Network", 150, 20, "ms", "Network: status change"},

	// Network Requests (Weak 3G: 150 ms RTT, 100 KB/s, +/-15 ms jitter)
	{"ios.net_weak_project_list_ms", "Weak 3G", 500, 50, "ms", "Weak 3G: project list"},
	{"ios.net_weak_channel_page_ms", "Weak 3G", 1500, 150, "ms", "Weak 3G: channel page (80 msgs)"},
	{"ios.net_weak_thread_list_ms", "Weak 3G", 3500, 250, "ms", "Weak 3G: thread list"},
	{"ios.net_weak_thread_detail_ms", "Weak 3G", 600, 60, "ms", "Weak 3G: thread detail"},
	{"ios.net_weak_send_message_ms", "Weak 3G", 500, 50, "ms", "Weak 3G: send message"},
	{"ios.net_weak_status_change_ms", "Weak 3G", 800, 80, "ms", "Weak 3G: status change"},
}

// Run is one line of history.jsonl.
type Run struct {
	At      string             `json:"at"`
	Source  string             `json:"source"`
	Passed  bool               `json:"passed"`
	Medians map[string]float64 `json:"medians"`
	P95     map[string]float64 `json:"p95"`
	Worst   map[string]float64 `json:"worst"`
	// Slow lists metrics whose median exceeded baseline by >20% and >Slack in this run.
	// A regression fails only when a metric appears in Slow for two consecutive runs.
	Slow   []string  `json:"slow,omitempty"`
	Failed []Finding `json:"failed,omitempty"`
	// Growth lists two-run regressions that a same-fixture A/B against the
	// last good commit attributed to a larger workload, not to code (FEN-835).
	Growth []Finding `json:"growth,omitempty"`
	// Rebased metrics start a new baseline at this run: older runs measured a
	// smaller workload and are no longer comparable.
	Rebased []string `json:"rebased,omitempty"`
}

// Finding is a metric over its budget, missing, or regressed for 2 consecutive runs.
type Finding struct {
	Metric   string  `json:"metric"`
	Label    string  `json:"label"`
	Kind     string  `json:"kind"` // "budget", "regression", "missing", or "workload"
	Value    float64 `json:"value"`
	Limit    float64 `json:"limit"`
	Baseline float64 `json:"baseline,omitempty"`
	Unit     string  `json:"unit"`
	Since    string  `json:"since,omitempty"`
	Until    string  `json:"until,omitempty"`
	// Reference is the median the Since commit measured on this run's fixture.
	Reference float64 `json:"reference,omitempty"`
	ABNote    string  `json:"ab_note,omitempty"`
}

// references maps a commit to the report files it produced on this run's
// fixture: -reference SHA=report.json,report.json (repeatable).
type references map[string][]string

func (r references) String() string { return fmt.Sprint(map[string][]string(r)) }

func (r references) Set(value string) error {
	sha, paths, ok := strings.Cut(value, "=")
	if !ok || sha == "" || paths == "" {
		return fmt.Errorf("want SHA=report.json[,report.json]")
	}
	r[sha] = append(r[sha], strings.Split(paths, ",")...)
	return nil
}

func judge(args []string) error {
	fs := flag.NewFlagSet("judge", flag.ExitOnError)
	dir := fs.String("results", "", "results directory: status.txt, latest.md, latest.json, history.jsonl, runs/")
	source := fs.String("source", "", "git commit SHA measured")
	dry := fs.Bool("dry", false, "write nothing; print each two-run regression's last good commit as \"since SHA\"")
	refs := references{}
	fs.Var(refs, "reference", "SHA=report.json,... measured by a last good commit on this run's fixture (repeatable)")
	fs.Parse(args)
	inputs := fs.Args()
	if *dir == "" || len(inputs) == 0 {
		return fmt.Errorf("usage: judge -results DIR -source SHA report.json...")
	}

	values, provenance, notes := readReports(inputs)
	history := readHistory(filepath.Join(*dir, "history.jsonl"))
	run := evaluate(values, history, *source, time.Now().UTC())
	if *dry {
		seen := map[string]bool{}
		for _, f := range run.Failed {
			if f.Kind == "regression" && f.Since != "" && !seen[f.Since] {
				seen[f.Since] = true
				fmt.Printf("since %s\n", f.Since)
			}
		}
		return nil
	}
	if len(refs) > 0 {
		measured := map[string]map[string][]float64{}
		for sha, paths := range refs {
			refValues, _, refNotes := readReports(paths)
			measured[sha] = refValues
			for _, n := range refNotes {
				notes = append(notes, "A/B "+short(sha)+": "+n)
			}
		}
		applyReferences(&run, measured)
	}

	return persist(*dir, run, provenance, notes)
}

// readReports merges the metric samples of benchmark report files.
func readReports(inputs []string) (map[string][]float64, map[string]any, []string) {
	values := map[string][]float64{}
	provenance := map[string]any{}
	var notes []string
	for _, path := range inputs {
		raw, err := os.ReadFile(path)
		if err != nil {
			notes = append(notes, fmt.Sprintf("%s: %v", filepath.Base(path), err))
			continue
		}
		var report map[string]any
		if err := json.Unmarshal(raw, &report); err != nil {
			notes = append(notes, fmt.Sprintf("%s: %v", filepath.Base(path), err))
			continue
		}
		if kind, _ := report["kind"].(string); kind != "" {
			if prov, ok := report["provenance"]; ok {
				provenance[kind] = prov
			}
		}
		metrics, _ := report["metrics"].(map[string]any)
		for name, m := range metrics {
			mMap, _ := m.(map[string]any)
			list, _ := mMap["values"].([]any)
			for _, v := range list {
				if f, ok := v.(float64); ok {
					values[name] = append(values[name], f)
				}
			}
		}
	}
	return values, provenance, notes
}

// applyReferences re-judges each two-run regression against the last good
// commit measured on the same fixture. When the old code is just as slow, the
// slowdown came from the workload: it is reported as growth, not failed, and
// the metric's baseline restarts here. Budget failures are never changed.
func applyReferences(run *Run, measured map[string]map[string][]float64) {
	var failed []Finding
	for _, f := range run.Failed {
		if f.Kind != "regression" {
			failed = append(failed, f)
			continue
		}
		refValues, ok := measured[f.Since]
		samples := append([]float64(nil), refValues[f.Metric]...)
		if !ok || len(samples) == 0 {
			f.ABNote = "last good commit produced no samples on this fixture"
			failed = append(failed, f)
			continue
		}
		sort.Float64s(samples)
		ref := round2(median(samples))
		f.Reference = ref
		var slack float64
		for _, b := range budgets {
			if b.Metric == f.Metric {
				slack = b.Slack
			}
		}
		if f.Value > ref*1.20 && f.Value-ref > slack {
			f.ABNote = "slower than the last good commit on the same fixture"
			failed = append(failed, f)
			continue
		}
		f.Kind = "workload"
		f.ABNote = "last good commit is as slow on the same fixture"
		run.Growth = append(run.Growth, f)
		run.Rebased = append(run.Rebased, f.Metric)
		var slow []string
		for _, metric := range run.Slow {
			if metric != f.Metric {
				slow = append(slow, metric)
			}
		}
		run.Slow = slow
	}
	run.Failed = failed
	run.Passed = len(run.Failed) == 0
}

func persist(dir string, run Run, provenance map[string]any, notes []string) error {
	if err := os.MkdirAll(filepath.Join(dir, "runs"), 0755); err != nil {
		return err
	}
	line, _ := json.Marshal(run)
	f, err := os.OpenFile(filepath.Join(dir, "history.jsonl"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	_, _ = f.Write(append(line, '\n'))
	_ = f.Close()

	statusLine := oneLineStatus(run)
	payload := map[string]any{
		"summary_line": statusLine,
		"run":          run,
		"provenance":   provenance,
		"notes":        notes,
	}
	pretty, _ := json.MarshalIndent(payload, "", "  ")
	_ = os.WriteFile(filepath.Join(dir, "latest.json"), append(pretty, '\n'), 0644)
	stamp := strings.NewReplacer(":", "", "-", "").Replace(run.At)
	_ = os.WriteFile(filepath.Join(dir, "runs", stamp+".json"), append(pretty, '\n'), 0644)
	_ = os.WriteFile(filepath.Join(dir, "status.txt"), []byte(statusLine+"\n"), 0644)

	md := renderMarkdown(run, statusLine, notes)
	_ = os.WriteFile(filepath.Join(dir, "latest.md"), []byte(md), 0644)
	fmt.Print(md)

	if !run.Passed {
		return fmt.Errorf("%d check(s) failed", len(run.Failed))
	}
	return nil
}

func evaluate(values map[string][]float64, history []Run, source string, now time.Time) Run {
	run := Run{
		At:      now.UTC().Format(time.RFC3339),
		Source:  source,
		Medians: map[string]float64{},
		P95:     map[string]float64{},
		Worst:   map[string]float64{},
	}

	var prevRun *Run
	if len(history) > 0 {
		prevRun = &history[len(history)-1]
	}

	for _, b := range budgets {
		v := append([]float64(nil), values[b.Metric]...)
		minimum := 1
		if b.Metric == "ios.keyboard_to_pixel_ms" || b.Metric == "ios.return_to_pixel_ms" {
			minimum = 50
		}
		if len(v) < minimum {
			run.Failed = append(run.Failed, Finding{
				Metric: b.Metric,
				Label:  b.Label,
				Kind:   "missing",
				Limit:  b.BudgetP95,
				Unit:   b.Unit,
			})
			continue
		}
		sort.Float64s(v)
		med := median(v)
		p95 := percentile(v, 0.95)
		worst := v[len(v)-1]
		run.Medians[b.Metric] = round2(med)
		run.P95[b.Metric] = round2(p95)
		run.Worst[b.Metric] = round2(worst)

		if p95 > b.BudgetP95 {
			f := Finding{
				Metric: b.Metric,
				Label:  b.Label,
				Kind:   "budget",
				Value:  round2(p95),
				Limit:  b.BudgetP95,
				Unit:   b.Unit,
				Since:  lastGood(history, b.Metric, b),
				Until:  source,
			}
			run.Failed = append(run.Failed, f)
			continue
		}

		// Regression check: >20% slower than baseline AND >Slack for TWO consecutive runs.
		base := baseline(history, b.Metric)
		if !math.IsNaN(base) && med > base*1.20 && (med-base) > b.Slack {
			run.Slow = append(run.Slow, b.Metric)
			if prevRun != nil && contains(prevRun.Slow, b.Metric) {
				f := Finding{
					Metric:   b.Metric,
					Label:    b.Label,
					Kind:     "regression",
					Value:    round2(med),
					Limit:    round2(base * 1.20),
					Baseline: round2(base),
					Unit:     b.Unit,
					Since:    lastGood(history, b.Metric, b),
					Until:    source,
				}
				run.Failed = append(run.Failed, f)
			}
		}
	}

	run.Passed = len(run.Failed) == 0
	return run
}

func readHistory(path string) []Run {
	f, err := os.Open(path)
	if err != nil {
		return nil
	}
	defer f.Close()
	var runs []Run
	s := bufio.NewScanner(f)
	s.Buffer(make([]byte, 1<<20), 1<<22)
	for s.Scan() {
		var r Run
		if json.Unmarshal(s.Bytes(), &r) == nil {
			runs = append(runs, r)
		}
	}
	return runs
}

// baseline is the median of medians from the last 5 good runs where the metric
// was neither failed nor flagged slow.
func baseline(history []Run, metric string) float64 {
	var v []float64
	for i := len(history) - 1; i >= 0 && len(v) < 5; i-- {
		r := history[i]
		m, ok := r.Medians[metric]
		if !ok || flagged(r, metric) || contains(r.Slow, metric) {
			continue
		}
		v = append(v, m)
		if contains(r.Rebased, metric) {
			break // older runs measured a smaller workload
		}
	}
	if len(v) == 0 {
		return math.NaN()
	}
	sort.Float64s(v)
	return median(v)
}

func flagged(r Run, metric string) bool {
	for _, f := range r.Failed {
		if f.Metric == metric {
			return true
		}
	}
	return false
}

func lastGood(history []Run, metric string, b Budget) string {
	for i := len(history) - 1; i >= 0; i-- {
		r := history[i]
		if _, ok := r.Medians[metric]; ok && !flagged(r, metric) && !contains(r.Slow, metric) && r.P95[metric] <= b.BudgetP95 {
			return r.Source
		}
	}
	return ""
}

func oneLineStatus(run Run) string {
	t, err := time.Parse(time.RFC3339, run.At)
	atDisplay := run.At
	if err == nil {
		loc := time.FixedZone("UTC+8", 8*3600)
		atDisplay = t.In(loc).Format("2006-01-02 15:04 (UTC+8)")
	}
	growth := ""
	if len(run.Growth) > 0 {
		var parts []string
		for _, f := range run.Growth {
			parts = append(parts, fmt.Sprintf("%s(med=%.1f%s,old=%.1f%s@%s)", f.Metric, f.Value, f.Unit, f.Reference, f.Unit, short(f.Since)))
		}
		growth = " | workload_growth=" + strings.Join(parts, ",")
	}
	if run.Passed {
		return fmt.Sprintf("PASS | %s | commit=%s | %d/%d ok%s", atDisplay, short(run.Source), len(run.Medians), len(budgets), growth)
	}
	var parts []string
	for _, f := range run.Failed {
		switch f.Kind {
		case "missing":
			parts = append(parts, fmt.Sprintf("%s(missing)", f.Metric))
		case "budget":
			parts = append(parts, fmt.Sprintf("%s(p95=%.1f%s>%.1f%s)", f.Metric, f.Value, f.Unit, f.Limit, f.Unit))
		default:
			parts = append(parts, fmt.Sprintf("%s(med=%.1f%s,base=%.1f%s,since=%s..%s)", f.Metric, f.Value, f.Unit, f.Baseline, f.Unit, short(f.Since), short(f.Until)))
		}
	}
	return fmt.Sprintf("FAIL | %s | commit=%s | failed=%s%s", atDisplay, short(run.Source), strings.Join(parts, ","), growth)
}

func renderMarkdown(run Run, statusLine string, notes []string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "%s\n\n", statusLine)
	if !run.Passed {
		b.WriteString("## Failures\n\n")
		for _, f := range run.Failed {
			switch f.Kind {
			case "missing":
				fmt.Fprintf(&b, "- FAIL %s (`%s`): missing or insufficient samples\n", f.Label, f.Metric)
			case "budget":
				fmt.Fprintf(&b, "- FAIL %s (`%s`): p95 %.1f %s > budget %.1f %s; since `%s`..`%s`\n",
					f.Label, f.Metric, f.Value, f.Unit, f.Limit, f.Unit, short(f.Since), short(f.Until))
			default:
				pct := 0.0
				if f.Baseline > 0 {
					pct = (f.Value/f.Baseline - 1) * 100
				}
				fmt.Fprintf(&b, "- FAIL %s (`%s`): median %.1f %s vs baseline %.1f %s (+%.0f%%, 2 consecutive runs); slow since `%s`..`%s`\n",
					f.Label, f.Metric, f.Value, f.Unit, f.Baseline, f.Unit, pct, short(f.Since), short(f.Until))
				if f.ABNote != "" {
					ref := "-"
					if f.Reference > 0 {
						ref = fmt.Sprintf("%.1f %s", f.Reference, f.Unit)
					}
					fmt.Fprintf(&b, "  - Same-fixture A/B: `%s` measured %s; %s\n", short(f.Since), ref, f.ABNote)
				}
			}
		}
		b.WriteString("\n")
	}
	if len(run.Growth) > 0 {
		b.WriteString("## Workload growth (not a code regression)\n\n")
		b.WriteString("Slower than the history baseline for two runs, but the last good commit is as slow on this run's fixture, so the data grew. Budgets still apply; the baseline restarts at this run.\n\n")
		for _, f := range run.Growth {
			pct := 0.0
			if f.Baseline > 0 {
				pct = (f.Value/f.Baseline - 1) * 100
			}
			fmt.Fprintf(&b, "- GROWTH %s (`%s`): median %.1f %s vs baseline %.1f %s (+%.0f%%); last good `%s` on the same fixture: %.1f %s\n",
				f.Label, f.Metric, f.Value, f.Unit, f.Baseline, f.Unit, pct, short(f.Since), f.Reference, f.Unit)
		}
		b.WriteString("\n")
	}
	b.WriteString("| Category | Check | Metric | Median | P95 | Budget | Status |\n")
	b.WriteString("| --- | --- | --- | ---: | ---: | ---: | --- |\n")
	for _, bd := range budgets {
		med, ok := run.Medians[bd.Metric]
		if !ok {
			fmt.Fprintf(&b, "| %s | %s | `%s` | - | - | %.1f %s | MISSING |\n", bd.Category, bd.Label, bd.Metric, bd.BudgetP95, bd.Unit)
			continue
		}
		p95 := run.P95[bd.Metric]
		st := "OK"
		if flagged(run, bd.Metric) {
			st = "FAIL"
		} else if contains(run.Rebased, bd.Metric) {
			st = "GROWTH"
		} else if contains(run.Slow, bd.Metric) {
			st = "WARN (1/2)"
		}
		fmt.Fprintf(&b, "| %s | %s | `%s` | %.1f %s | %.1f %s | %.1f %s | %s |\n",
			bd.Category, bd.Label, bd.Metric, med, bd.Unit, p95, bd.Unit, bd.BudgetP95, bd.Unit, st)
	}
	for _, n := range notes {
		fmt.Fprintf(&b, "\nNote: %s\n", n)
	}
	return b.String()
}

func median(sorted []float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	if n%2 == 1 {
		return sorted[n/2]
	}
	return (sorted[n/2-1] + sorted[n/2]) / 2
}

func percentile(sorted []float64, p float64) float64 {
	n := len(sorted)
	if n == 0 {
		return 0
	}
	idx := int(math.Ceil(float64(n)*p)) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	return sorted[idx]
}

func round2(v float64) float64 {
	return math.Round(v*100) / 100
}

func contains(list []string, target string) bool {
	for _, s := range list {
		if s == target {
			return true
		}
	}
	return false
}

func short(sha string) string {
	if len(sha) > 8 {
		return sha[:8]
	}
	if sha == "" {
		return "?"
	}
	return sha
}
