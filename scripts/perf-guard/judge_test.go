package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeReport(t *testing.T, dir, name string, metrics map[string][]float64) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := writeMetrics(path, "board", "", "test", metrics, nil); err != nil {
		t.Fatal(err)
	}
	return path
}

func boardOK(post float64) map[string][]float64 {
	return map[string][]float64{
		"board.post_message_ms":  {post, post, post, post, post},
		"board.wait_wakes_ms":    {1, 1, 1},
		"board.channel_page_ms":  {1, 1, 1},
		"board.older_page_ms":    {1, 1, 1},
		"board.project_list_ms":  {1, 1, 1},
		"board.thread_list_ms":   {1, 1, 1},
		"board.thread_detail_ms": {1, 1, 1},
		"board.mark_done_ms":     {1, 1, 1},
		"board.routines_ms":      {1, 1, 1},
	}
}

func latest(t *testing.T, dir string) (string, Run) {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join(dir, "latest.json"))
	if err != nil {
		t.Fatal(err)
	}
	var doc struct {
		StatusLine string `json:"status_line"`
		Run        Run    `json:"run"`
	}
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	return doc.StatusLine, doc.Run
}

// A single >20% median slowdown records a warning without failing; two
// consecutive slow runs fail with Kind="regression" and the commit range.
// Offline Mac metrics are skipped without failing.
func TestJudgeRequiresTwoConsecutiveRegressions(t *testing.T) {
	dir := t.TempDir()
	results := filepath.Join(dir, "results")
	for i, sha := range []string{"aaaaaaaa1", "bbbbbbbb2", "cccccccc3"} {
		judge([]string{"-results", results, "-source", sha, writeReport(t, dir, "b.json", boardOK(20+float64(i)))})
	}
	// First slow run (>20% over 21ms and >15ms slack): warning only for board.post_message_ms.
	judge([]string{"-results", results, "-source", "dddddddd4", writeReport(t, dir, "b.json", boardOK(45))})
	_, run1 := latest(t, results)
	for _, f := range run1.Failed {
		if f.Metric == "board.post_message_ms" {
			t.Fatalf("first slow run should warn, not fail: %+v", f)
		}
	}
	var warned bool
	for _, w := range run1.Warnings {
		if w.Metric == "board.post_message_ms" && w.Kind == "regression_pending" {
			warned = true
		}
	}
	if !warned {
		t.Fatalf("expected regression_pending warning on first slow run, got %+v", run1.Warnings)
	}

	// Second consecutive slow run: must fail as regression with since=cccccccc3..eeeeeeee5.
	if err := judge([]string{"-results", results, "-source", "eeeeeeee5", writeReport(t, dir, "b.json", boardOK(48))}); err == nil {
		t.Fatal("second consecutive slow run passed")
	}
	statusLine, run2 := latest(t, results)
	var found *Finding
	for i, f := range run2.Failed {
		if f.Metric == "board.post_message_ms" {
			found = &run2.Failed[i]
		}
	}
	if found == nil || found.Kind != "regression" || found.Since != "cccccccc3" || found.Until != "eeeeeeee5" || found.Baseline != 21 {
		t.Fatalf("post finding %+v", found)
	}
	if !strings.HasPrefix(statusLine, "STATUS: FAIL | commit=eeeeeeee |") || !strings.Contains(statusLine, "board.post_message_ms") {
		t.Fatalf("unexpected status line: %s", statusLine)
	}
	for _, f := range run2.Failed {
		if strings.HasPrefix(f.Metric, "mac.") {
			t.Fatalf("offline Mac failed the run: %+v", f)
		}
	}
	if len(run2.Skipped) == 0 {
		t.Fatalf("expected skipped mac.* metrics when offline")
	}
	md, _ := os.ReadFile(filepath.Join(results, "latest.md"))
	if !strings.HasPrefix(string(md), "STATUS: FAIL | commit=eeeeeeee |") || !strings.Contains(string(md), "slow since `cccccccc`..`eeeeeeee`") {
		t.Fatalf("summary:\n%s", md)
	}
	// Recovery: the regressed runs are not used as baseline, so the next normal
	// run clears the board failure.
	judge([]string{"-results", results, "-source", "ffffffff6", writeReport(t, dir, "b.json", boardOK(22))})
	_, run3 := latest(t, results)
	for _, f := range run3.Failed {
		if strings.HasPrefix(f.Metric, "board.") {
			t.Fatalf("board check still failing after recovery: %+v", f)
		}
	}
}

func fullRequiredOK(openMs, postMs float64) map[string][]float64 {
	m := map[string][]float64{}
	for _, b := range budgets {
		if strings.HasPrefix(b.Metric, "mac.") {
			continue
		}
		val := 1.0
		switch b.Metric {
		case "desktop.open_channel_ms":
			val = openMs
		case "board.post_message_ms":
			val = postMs
		case "desktop.idle_animation_frames_per_s":
			val = 0.0
		}
		m[b.Metric] = []float64{val, val, val, val, val}
	}
	return m
}

func TestJudgeClassifiesSameFixtureDataChangeWithoutFailing(t *testing.T) {
	dir := t.TempDir()
	results := filepath.Join(dir, "results")
	for _, sha := range []string{"aaaaaaaa1", "bbbbbbbb2", "cccccccc3"} {
		if err := judge([]string{"-results", results, "-source", sha, writeReport(t, dir, "r.json", fullRequiredOK(45, 20))}); err != nil {
			t.Fatalf("clean baseline %s failed: %v", sha, err)
		}
	}
	// First slow run: warning only.
	if err := judge([]string{"-results", results, "-source", "dddddddd4", writeReport(t, dir, "r.json", fullRequiredOK(75, 20))}); err != nil {
		t.Fatalf("first slow run should warn, not fail: %v", err)
	}
	// Second slow run with matched-fixture comparison showing baseline commit is
	// equally slow (74 ms vs 75 ms): must PASS and classify as data_change.
	cmp := writeReport(t, dir, "cmp.json", map[string][]float64{
		"desktop.open_channel_ms": {74, 74, 74, 74, 74},
	})
	if err := judge([]string{"-results", results, "-source", "eeeeeeee5", "-compare-source", "cccccccc3", "-compare", cmp, writeReport(t, dir, "r.json", fullRequiredOK(75, 20))}); err != nil {
		t.Fatalf("data-change run should pass, got error: %v", err)
	}
	statusLine, run := latest(t, results)
	if !run.Passed || !strings.HasPrefix(statusLine, "STATUS: PASS | commit=eeeeeeee |") {
		t.Fatalf("expected PASS status line, got %q (passed=%v failed=%+v)", statusLine, run.Passed, run.Failed)
	}
	if len(run.Failed) != 0 {
		t.Fatalf("expected no failures for data change, got %+v", run.Failed)
	}
	if len(run.DataChanges) != 1 || run.DataChanges[0].Metric != "desktop.open_channel_ms" || run.DataChanges[0].Kind != "data_change" || run.DataChanges[0].CompareCommit != "cccccccc3" || run.DataChanges[0].CompareValue != 74 {
		t.Fatalf("unexpected data_changes: %+v", run.DataChanges)
	}
	md, _ := os.ReadFile(filepath.Join(results, "latest.md"))
	if !strings.Contains(string(md), "DATA CHANGE") || !strings.Contains(string(md), "data change, not code regression") {
		t.Fatalf("summary missing data change note:\n%s", md)
	}
}

func TestJudgeFailsRealCodeRegressionWithSameFixtureComparison(t *testing.T) {
	dir := t.TempDir()
	results := filepath.Join(dir, "results")
	for _, sha := range []string{"aaaaaaaa1", "bbbbbbbb2", "cccccccc3"} {
		if err := judge([]string{"-results", results, "-source", sha, writeReport(t, dir, "r.json", fullRequiredOK(45, 20))}); err != nil {
			t.Fatalf("clean baseline %s failed: %v", sha, err)
		}
	}
	if err := judge([]string{"-results", results, "-source", "dddddddd4", writeReport(t, dir, "r.json", fullRequiredOK(80, 20))}); err != nil {
		t.Fatalf("first slow run should warn: %v", err)
	}
	// Baseline commit is still fast (46 ms) on the same fixture -> real code regression -> FAIL.
	cmp := writeReport(t, dir, "cmp.json", map[string][]float64{
		"desktop.open_channel_ms": {46, 46, 46, 46, 46},
	})
	if err := judge([]string{"-results", results, "-source", "eeeeeeee5", "-compare-source", "cccccccc3", "-compare", cmp, writeReport(t, dir, "r.json", fullRequiredOK(80, 20))}); err == nil {
		t.Fatal("real code regression passed")
	}
	_, run := latest(t, results)
	if len(run.Failed) != 1 || run.Failed[0].Kind != "regression" || run.Failed[0].CompareCommit != "cccccccc3" || run.Failed[0].CompareValue != 46 {
		t.Fatalf("expected regression finding with comparison details, got %+v", run.Failed)
	}
	if len(run.DataChanges) != 0 {
		t.Fatalf("real code regression must not be classified as data_change: %+v", run.DataChanges)
	}
}

func TestJudgeStillFailsP95BudgetEvenWhenSameFixtureSlow(t *testing.T) {
	dir := t.TempDir()
	results := filepath.Join(dir, "results")
	for _, sha := range []string{"aaaaaaaa1", "bbbbbbbb2"} {
		if err := judge([]string{"-results", results, "-source", sha, writeReport(t, dir, "r.json", fullRequiredOK(45, 20))}); err != nil {
			t.Fatalf("clean baseline %s failed: %v", sha, err)
		}
	}
	// 250 ms exceeds the 200 ms p95 budget; must FAIL as budget even if baseline is also 250 ms.
	cmp := writeReport(t, dir, "cmp.json", map[string][]float64{
		"desktop.open_channel_ms": {250, 250, 250, 250, 250},
	})
	if err := judge([]string{"-results", results, "-source", "cccccccc3", "-compare-source", "bbbbbbbb2", "-compare", cmp, writeReport(t, dir, "r.json", fullRequiredOK(250, 20))}); err == nil {
		t.Fatal("over-budget p95 passed")
	}
	_, run := latest(t, results)
	if len(run.Failed) != 1 || run.Failed[0].Kind != "budget" || run.Failed[0].Metric != "desktop.open_channel_ms" {
		t.Fatalf("expected budget failure, got %+v", run.Failed)
	}
}

func TestCandidatesEmitsOnlySecondConsecutiveRegressions(t *testing.T) {
	dir := t.TempDir()
	results := filepath.Join(dir, "results")
	for _, sha := range []string{"aaaaaaaa1", "bbbbbbbb2"} {
		if err := judge([]string{"-results", results, "-source", sha, writeReport(t, dir, "r.json", fullRequiredOK(45, 20))}); err != nil {
			t.Fatal(err)
		}
	}
	history := readHistory(filepath.Join(results, "history.jsonl"))
	// 1st slow run -> no candidates yet.
	plan1 := computeCandidates(history, fullRequiredOK(75, 20), "cccccccc3")
	if len(plan1.Metrics) != 0 {
		t.Fatalf("1st slow run should have no candidates, got %+v", plan1)
	}
	// Record 1st slow run, then check 2nd slow run -> desktop.open_channel_ms candidate with baseline bbbbbbbb2.
	if err := judge([]string{"-results", results, "-source", "cccccccc3", writeReport(t, dir, "r.json", fullRequiredOK(75, 20))}); err != nil {
		t.Fatal(err)
	}
	history = readHistory(filepath.Join(results, "history.jsonl"))
	plan2 := computeCandidates(history, fullRequiredOK(78, 20), "dddddddd4")
	if len(plan2.Metrics) != 1 || plan2.Metrics[0] != "desktop.open_channel_ms" {
		t.Fatalf("expected open_channel candidate, got %+v", plan2)
	}
	if plan2.BaselineCommit != "bbbbbbbb2" {
		t.Fatalf("expected baseline bbbbbbbb2, got %+v", plan2)
	}
	if len(plan2.DesktopOps) != 1 || plan2.DesktopOps[0] != "open" {
		t.Fatalf("expected desktop op 'open', got %+v", plan2.DesktopOps)
	}
}
