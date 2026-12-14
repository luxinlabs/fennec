package main

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"sort"
	"strings"
	"time"

	"fennec/internal/board"
)

// boardBench times the cloud board's own server-side processing on a copy of
// the real board (never the live one: it posts and toggles a probe thread):
// project list, channel paging, thread list & detail, send + long-poll wake,
// Mark done status transition, and routines reads.
func boardBench(args []string) error {
	fs := flag.NewFlagSet("board", flag.ExitOnError)
	home := fs.String("home", "", "home holding a COPY of .fen/board (posts are written to it)")
	project := fs.String("project", "", "project to post to (default: the longest channel)")
	out := fs.String("out", "", "results JSON to write")
	source := fs.String("source", "", "board source commit")
	count := fs.Int("count", 20, "samples per operation")
	fs.Parse(args)
	if *home == "" || *out == "" {
		return fmt.Errorf("-home and -out are required")
	}
	s := board.Store{Home: *home}
	h := s.Handler()
	serve := func(method, path, body string) (int, []byte, float64) {
		r := httptest.NewRequest(method, path, strings.NewReader(body))
		r.Host = "board.fennec"
		w := httptest.NewRecorder()
		start := time.Now()
		h.ServeHTTP(w, r)
		return w.Code, w.Body.Bytes(), float64(time.Since(start).Microseconds()) / 1000
	}
	if *project == "" {
		_, raw, _ := serve("GET", "/v1/projects", "")
		var projects []struct {
			ID      string `json:"id"`
			Deleted bool   `json:"deleted"`
		}
		json.Unmarshal(raw, &projects)
		most := -1
		for _, p := range projects {
			c, err := s.Main(p.ID)
			if !p.Deleted && err == nil && len(c.Messages) > most {
				most, *project = len(c.Messages), p.ID
			}
		}
	}
	if *project == "" {
		return fmt.Errorf("no project in %s", *home)
	}
	base := "/v1/projects/" + *project
	// Create a dedicated probe request on the board COPY for Mark done status
	// transitions and thread detail reads (preferring a real existing thread
	// for detail reads when available).
	detailThread := 0
	if _, rawReqs, _ := serve("GET", base+"/requests", ""); len(rawReqs) > 0 {
		var reqs []struct {
			Number int `json:"number"`
		}
		if json.Unmarshal(rawReqs, &reqs) == nil && len(reqs) > 0 {
			detailThread = reqs[0].Number
		}
	}
	probeReq, err := s.CreateRequest(*project, "perf-guard", "Perf guard probe thread", "Synthetic probe on board copy for status transition benchmark.")
	if err != nil {
		return fmt.Errorf("create probe request: %w", err)
	}
	if detailThread == 0 {
		detailThread = probeReq.Number
	}

	samples := map[string][]float64{}
	for i := 0; i < *count; i++ {
		c, err := s.Main(*project)
		if err != nil {
			return err
		}
		woke := make(chan time.Time, 1)
		go func() {
			serve("GET", fmt.Sprintf("%s/main/bare/wait/%s/after/%d", base, c.Stamp(), max(c.Next-1, 0)), "")
			woke <- time.Now()
		}()
		time.Sleep(20 * time.Millisecond)
		code, raw, ms := serve("POST", base+"/main/messages", `{"author":"perf-guard","body":"perf-guard send sample"}`)
		posted := time.Now()
		if code != http.StatusOK {
			return fmt.Errorf("post: %d %s", code, raw)
		}
		samples["board.post_message_ms"] = append(samples["board.post_message_ms"], ms)
		select {
		case at := <-woke:
			samples["board.wait_wakes_ms"] = append(samples["board.wait_wakes_ms"], float64(max(0, at.Sub(posted)).Microseconds())/1000)
		case <-time.After(5 * time.Second):
			return fmt.Errorf("the parked channel wait never woke")
		}
		_, page, ms := serve("GET", base+"/main/bare/last/30", "")
		samples["board.channel_page_ms"] = append(samples["board.channel_page_ms"], ms)
		var first struct {
			Messages []struct {
				ID int `json:"id"`
			} `json:"messages"`
		}
		json.Unmarshal(page, &first)
		if len(first.Messages) > 0 {
			_, _, ms = serve("GET", fmt.Sprintf("%s/main/bare/before/%d/last/30", base, first.Messages[0].ID), "")
			samples["board.older_page_ms"] = append(samples["board.older_page_ms"], ms)
		}
		_, _, ms = serve("GET", "/v1/projects", "")
		samples["board.project_list_ms"] = append(samples["board.project_list_ms"], ms)
		_, _, ms = serve("GET", base+"/requests", "")
		samples["board.thread_list_ms"] = append(samples["board.thread_list_ms"], ms)
		if code, _, ms := serve("GET", fmt.Sprintf("%s/requests/%d", base, detailThread), ""); code == http.StatusOK {
			samples["board.thread_detail_ms"] = append(samples["board.thread_detail_ms"], ms)
		}
		targetStatus := "resolved"
		if i%2 == 1 {
			targetStatus = "you"
		}
		if code, raw, ms := serve("PATCH", fmt.Sprintf("%s/requests/%d", base, probeReq.Number), fmt.Sprintf(`{"status":%q}`, targetStatus)); code == http.StatusOK {
			samples["board.mark_done_ms"] = append(samples["board.mark_done_ms"], ms)
		} else {
			return fmt.Errorf("mark_done (%s): %d %s", targetStatus, code, raw)
		}
		if code, _, ms := serve("GET", base+"/ingestions?include_retired=1&view=summary", ""); code == http.StatusOK {
			samples["board.routines_ms"] = append(samples["board.routines_ms"], ms)
		}
	}
	payloads := map[string]map[string]int{}
	for _, view := range []string{"legacy", "summary"} {
		query := "?include_retired=1"
		if view == "summary" {
			query += "&view=summary"
		}
		code, body, _ := serve("GET", base+"/ingestions"+query, "")
		if code != http.StatusOK {
			return fmt.Errorf("Monitors %s payload: HTTP %d", view, code)
		}
		var compressed bytes.Buffer
		writer, err := gzip.NewWriterLevel(&compressed, gzip.BestSpeed)
		if err != nil {
			return err
		}
		if _, err := writer.Write(body); err != nil {
			return err
		}
		if err := writer.Close(); err != nil {
			return err
		}
		payloads[view] = map[string]int{"json_bytes": len(body), "gzip_bytes": compressed.Len()}
	}
	host, _ := os.Hostname()
	return writeMetrics(*out, "board", *source, host, samples, map[string]any{
		"project":           *project,
		"routines_payloads": payloads,
		"boundary":          "cloud-local board HTTP handler processing time on a copy of the live board (no network)",
	})
}

// macProbe times the Mac's real daemon and Mac→cloud network path:
//   - Local daemon processing (`mac.local_daemon_ms`): `board.local.call` served
//     from the Mac's local replica via `~/.config/fennec/ipc/control.sock`.
//   - Mac → cloud RTT & TTFB (`mac.ttfb_ms`, `mac.network_rtt_ms`,
//     `mac.channel_head_ms`): `board.call` over the resident stream, recording
//     both first-byte arrival and full response completion.
//   - Per-operation Mac → cloud end-to-end reads and safe write probes:
//     project list, channel first/older page, thread list (the project's first
//     index page, as the Desktop reads it) & detail, routines,
//     send (404 probe), and Mark done (404 probe).
func macProbe(args []string) error {
	fs := flag.NewFlagSet("mac", flag.ExitOnError)
	alias := fs.String("ssh", "", "ssh alias of the Mac")
	project := fs.String("project", "", "a real project for read probes")
	thread := fs.Int("thread", 0, "a real thread number for thread detail probes (optional)")
	out := fs.String("out", "", "results JSON to write")
	count := fs.Int("count", 5, "samples per operation")
	routinesView := fs.String("routines-view", "summary", "Monitors list view: summary or legacy")
	source := fs.String("source", "", "verified cloud board source commit")
	fs.Parse(args)
	if *alias == "" || *out == "" || *project == "" {
		return fmt.Errorf("-ssh, -project and -out are required")
	}
	if *routinesView != "summary" && *routinesView != "legacy" {
		return fmt.Errorf("-routines-view must be summary or legacy")
	}
	routinesQuery := "?include_retired=1"
	if *routinesView == "summary" {
		routinesQuery += "&view=summary"
	}
	script := fmt.Sprintf(`use strict; use IO::Socket::UNIX; use Time::HiRes qw(time sleep);
my $home = $ENV{HOME};
open(my $f, "<", "$home/.config/fennec/board-scope.json") or die "no board scope";
my $scope = do { local $/; <$f> } =~ /"namespace"\s*:\s*"([0-9a-f]+)"/ ? $1 : "";
sub call {
  my ($rpc, $method, $path, $body) = @_;
  my $t0 = time;
  my $s = IO::Socket::UNIX->new(Peer => "$home/.config/fennec/ipc/control.sock") or return ("connect", 0, 0, "");
  my $id = "perf-guard-" . int(time * 1e6);
  my $b = defined $body ? $body : "null";
  my $req = qq({"version":1,"id":"$id","method":"$rpc","params":{"method":"$method","path":"$path","body":$b,"scope":"$scope"}}\n);
  syswrite($s, $req);
  my ($ch, $t1, $reply) = ("", $t0, "");
  eval {
    local $SIG{ALRM} = sub { die "timeout\n" };
    alarm(15);
    my $n = sysread($s, $ch, 1);
    $t1 = time;
    $reply = $n ? $ch : "";
    while ($n && index($reply, "\n") < 0) {
      my $chunk = "";
      my $r = sysread($s, $chunk, 65536);
      last if !$r;
      $reply .= $chunk;
    }
    alarm(0);
  };
  my $t2 = time;
  close $s;
  return ("timeout", ($t1 - $t0) * 1000, ($t2 - $t0) * 1000, "") if $@;
  my $status = $reply =~ /"error"\s*:\s*\{[^}]*"code"\s*:\s*"([a-z_]+)"/ ? $1 : ($reply =~ /"result"/ ? "ok" : "bad");
  return ($status, ($t1 - $t0) * 1000, ($t2 - $t0) * 1000, $reply);
}
my $project = %q;
my $thread = %d;
my $routines_query = %q;
# Discover an older-page cursor and thread id once before timing.
my ($ps, $pt1, $pt2, $page_reply) = call("board.call", "GET", "/v1/projects/$project/main/bare/last/30");
my $before_id = 0;
if ($page_reply =~ /"messages"\s*:\s*\[\s*\{\s*"id"\s*:\s*(\d+)/) { $before_id = $1; }
if ($thread <= 0) {
  my ($ts, $tt1, $tt2, $tr) = call("board.call", "GET", "/v1/projects/$project/requests");
  if ($tr =~ /"number"\s*:\s*(\d+)/) { $thread = $1; }
}
for my $i (1..%d) {
  my ($ls, $lt1, $lt2) = call("board.local.call", "GET", "/v1/projects");
  my ($hs, $ht1, $ht2) = call("board.call", "GET", "/v1/projects/$project/main/head");
  my ($prs, $prt1, $prt2) = call("board.call", "GET", "/v1/projects");
  my ($pgs, $pgt1, $pgt2) = call("board.call", "GET", "/v1/projects/$project/main/bare/last/30");
  my ($os, $ot1, $ot2) = $before_id > 0 ? call("board.call", "GET", "/v1/projects/$project/main/bare/before/$before_id/last/30") : ("skip", 0, 0);
  # FEN-665: the Desktop's request list reads /requests/index from the cloud;
  # the whole /requests list (~1 MB) it reads from this Mac's replica.
  my ($tls, $tlt1, $tlt2) = call("board.call", "GET", "/v1/projects/$project/requests/index");
  my ($tds, $tdt1, $tdt2) = $thread > 0 ? call("board.call", "GET", "/v1/projects/$project/requests/$thread") : ("skip", 0, 0);
  my ($rts, $rtt1, $rtt2, $rtbody) = call("board.call", "GET", "/v1/projects/$project/ingestions$routines_query");
  my ($ss, $st1, $st2) = call("board.local.call", "POST", "/v1/projects/perf-guard-probe-000000/main/messages", '{"author":"perf-guard","body":"probe"}');
  my ($ms, $mt1, $mt2) = call("board.call", "PATCH", "/v1/projects/perf-guard-probe-000000/requests/1", '{"status":"resolved"}');
  printf "local %%s %%.3f\n", $ls, $lt2;
  printf "ttfb %%s %%.3f\n", $hs, $ht1;
  printf "head %%s %%.3f\n", $hs, $ht2;
  printf "net_rtt %%s %%.3f\n", ($hs eq "ok" && $ls eq "ok" ? "ok" : "skip"), ($ht2 > $lt2 ? $ht2 - $lt2 : 0);
  printf "projects %%s %%.3f\n", $prs, $prt2;
  printf "page %%s %%.3f\n", $pgs, $pgt2;
  printf "older %%s %%.3f\n", $os, $ot2;
  printf "threads %%s %%.3f\n", $tls, $tlt2;
  printf "thread_detail %%s %%.3f\n", $tds, $tdt2;
  printf "routines %%s %%.3f\n", $rts, $rtt2;
  printf "routines_bytes %%s %%d\n", $rts, length($rtbody);
  printf "routines_scripts %%s %%d\n", $rts, ($rtbody =~ /"script"\s*:/ ? 1 : 0);
  printf "send %%s %%.3f\n", $ss, $st2;
  printf "mark_done %%s %%.3f\n", $ms, $mt2;
  sleep 0.3;
}`, *project, *thread, routinesQuery, *count)
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "ssh",
		"-o", "ControlMaster=no", "-o", "ControlPath=none",
		"-o", "BatchMode=yes", "-o", "ConnectTimeout=15",
		"-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=3",
		*alias, "perl")
	cmd.Stdin = strings.NewReader(script)
	raw, err := cmd.CombinedOutput()
	if err != nil {
		return fmt.Errorf("mac probe: %v: %s", err, strings.TrimSpace(string(raw)))
	}
	metricMap := map[string]struct {
		metric string
		expect string
	}{
		"local":         {"mac.local_daemon_ms", "ok"},
		"ttfb":          {"mac.ttfb_ms", "ok"},
		"head":          {"mac.channel_head_ms", "ok"},
		"net_rtt":       {"mac.network_rtt_ms", "ok"},
		"projects":      {"mac.project_list_ms", "ok"},
		"page":          {"mac.channel_page_ms", "ok"},
		"older":         {"mac.older_page_ms", "ok"},
		"threads":       {"mac.thread_list_ms", "ok"},
		"thread_detail": {"mac.thread_detail_ms", "ok"},
		"routines":      {"mac.routines_ms", "ok"},
		// Probe project does not exist: not_found proves the cloud board answered.
		"send":      {"mac.send_round_trip_ms", "not_found"},
		"mark_done": {"mac.mark_done_round_trip_ms", "not_found"},
	}
	samples := map[string][]float64{}
	for _, line := range strings.Split(strings.TrimSpace(string(raw)), "\n") {
		var key, status string
		var ms float64
		if n, _ := fmt.Sscanf(line, "%s %s %f", &key, &status, &ms); n != 3 {
			continue
		}
		if spec, ok := metricMap[key]; ok && status == spec.expect {
			samples[spec.metric] = append(samples[spec.metric], ms)
		}
	}
	if len(samples) == 0 {
		return fmt.Errorf("mac probe: no samples in %q", raw)
	}
	payloads := map[string][]float64{}
	for _, line := range strings.Split(string(raw), "\n") {
		var key, status string
		var value float64
		if _, err := fmt.Sscan(line, &key, &status, &value); err == nil && status == "ok" && (key == "routines_bytes" || key == "routines_scripts") {
			payloads[key] = append(payloads[key], value)
		}
	}
	err = writeMetrics(*out, "mac", *source, *alias, samples, map[string]any{
		"routines_view":           *routinesView,
		"payloads":                payloads,
		"payload_boundary":        "Uncompressed control.sock response bytes, including the RPC envelope; routines_scripts is 1 when the response contains a script field",
		"client_location":         "unknown; SSH alias is not evidence of network location",
		"client_network_provider": "unknown",
		"server_environment":      "cloud board reached through the Mac resident stream; provider, region and zone not verified by this probe",
		"boundary":                "Mac daemon control.sock: local_daemon_ms is local replica read; all other mac.* metrics traverse daemon + resident stream to the cloud board and back (ttfb_ms is first byte from control.sock; network_rtt_ms subtracts local_daemon_ms from channel_head_ms)",
	})
	if err != nil {
		return err
	}
	if len(samples["mac.routines_ms"]) != *count {
		return fmt.Errorf("mac probe: Monitors returned %d successful samples, expected %d; raw statuses: %s", len(samples["mac.routines_ms"]), *count, raw)
	}
	if *routinesView == "summary" {
		for _, present := range payloads["routines_scripts"] {
			if present != 0 {
				return fmt.Errorf("mac probe: summary still contains scripts; verify the serving cloud version")
			}
		}
	}
	return nil
}

func writeMetrics(out, kind, source, host string, samples map[string][]float64, extra map[string]any) error {
	metrics := map[string]any{}
	for name, values := range samples {
		sort.Float64s(values)
		med := median(values)
		p95 := percentile(values, 0.95)
		worst := values[len(values)-1]
		metrics[name] = map[string]any{"n": len(values), "median": med, "p95": p95, "worst": worst, "values": values}
		fmt.Printf("%s median %.1f p95 %.1f worst %.1f (n=%d)\n", name, med, p95, worst, len(values))
	}
	report := map[string]any{"kind": kind, "source": source, "host": host, "at": time.Now().UTC().Format(time.RFC3339), "metrics": metrics}
	for k, v := range extra {
		report[k] = v
	}
	raw, _ := json.MarshalIndent(report, "", "  ")
	return os.WriteFile(out, append(raw, '\n'), 0600)
}

func median(sorted []float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	return (sorted[(len(sorted)-1)/2] + sorted[len(sorted)/2]) / 2
}

func percentile(sorted []float64, p float64) float64 {
	if len(sorted) == 0 {
		return 0
	}
	idx := int(math.Ceil(float64(len(sorted))*p)) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(sorted) {
		idx = len(sorted) - 1
	}
	return sorted[idx]
}
