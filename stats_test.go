package main

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"strings"
	"testing"
	"time"
)

var (
	statsNow  = time.Date(2026, 12, 3, 14, 30, 0, 0, time.UTC) // a Thursday
	statsZone = time.FixedZone("UTC+2", 2*3600)
)

func openStatsDB(t *testing.T) *metricsDB {
	t.Helper()
	m, err := openMetricsDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { m.close(time.Second) })
	return m
}

func execDB(t *testing.T, m *metricsDB, query string, args ...any) {
	t.Helper()
	if _, err := m.db.Exec(query, args...); err != nil {
		t.Fatal(err)
	}
}

func seedRun(t *testing.T, m *metricsDB, id string, at time.Time, outcome string) {
	execDB(t, m, `INSERT INTO ai_runs (run_id, repo, number, head_sha, attempt, started_at, finished_at, outcome, app_version)
VALUES (?, 'o/r', 1, 'abc', 1, ?, ?, ?, 'test')`, id, dbTime(at), dbTime(at), outcome)
}

// seedStep adds a step; tok nil is a step with no usage report, cost nil an unpriced one.
func seedStep(t *testing.T, m *metricsDB, run string, seq int, step string, at time.Time, wallMs int64, status string, tok *[4]int, cost *float64) {
	var in, out, cr, cw any
	if tok != nil {
		in, out, cr, cw = tok[0], tok[1], tok[2], tok[3]
	}
	execDB(t, m, `INSERT INTO ai_steps (run_id, seq, step, agent, started_at, finished_at, wall_ms, input_tokens, output_tokens,
  cache_read_tokens, cache_write_tokens, cost_usd, status) VALUES (?,?,?,'claude',?,?,?,?,?,?,?,?,?)`,
		run, seq, step, dbTime(at), dbTime(at), wallMs, in, out, cr, cw, cost, status)
}

func seedModel(t *testing.T, m *metricsDB, run string, seq int, model string, cost *float64) {
	execDB(t, m, `INSERT INTO ai_step_models VALUES (?,?,?,10,1,5,2,?)`, run, seq, model, cost)
}

func seedChat(t *testing.T, m *metricsDB, id string, at time.Time, wallMs int64, cost *float64) {
	execDB(t, m, `INSERT INTO ai_chat_answers (chat_id, seq, repo, number, head_sha, agent, started_at, finished_at, wall_ms,
  input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd, status, app_version)
VALUES (?, 0, 'o/r', 1, 'abc', 'claude', ?, ?, ?, 10, 1, 5, 2, ?, 'done', 'test')`, id, dbTime(at), dbTime(at), wallMs, cost)
}

// checkBuckets checks that the buckets cover [since, until) without gaps, start on the local clock and add up to the totals.
func checkBuckets(t *testing.T, r statsRange, d statsData) {
	t.Helper()
	since, until := statsBounds(statsNow, r)
	bs := d.edges
	if len(bs) == 0 || len(bs) > 31 || !bs[0].lo.Equal(since) || !bs[len(bs)-1].hi.Equal(until) {
		t.Fatalf("%s: %d buckets from %v to %v", r.Key, len(bs), bs[0].lo, bs[len(bs)-1].hi)
	}
	var usd float64
	var runs int
	for i, b := range bs {
		if i > 0 && (!b.lo.Equal(bs[i-1].hi) || !nextEdge(b.lo.Add(-time.Nanosecond).In(statsZone), r.bucket).Equal(b.lo)) {
			t.Errorf("%s: bucket %d starts at %v, after %v", r.Key, i, b.lo, bs[i-1].hi)
		}
		usd, runs = usd+d.bucketUSD[i], runs+d.bucketRuns[i]
	}
	if math.Abs(usd-d.Total.USD) > 1e-9 || runs != d.RunsTotal {
		t.Errorf("%s: buckets $%v %d runs, totals $%v %d runs", r.Key, usd, runs, d.Total.USD, d.RunsTotal)
	}
	if len(d.CostChart.Bars) != len(bs) || len(d.RunsChart.Bars) != len(bs) {
		t.Errorf("%s: %d and %d bars for %d buckets", r.Key, len(d.CostChart.Bars), len(d.RunsChart.Bars), len(bs))
	}
}

func TestStatsRangeEdges(t *testing.T) {
	for _, r := range statsRanges {
		m := openStatsDB(t)
		since, until := statsBounds(statsNow, r)
		for i, at := range []time.Time{since.Add(-time.Second), since, statsNow, until} { // in: since and now
			id := fmt.Sprintf("r%d", i)
			seedRun(t, m, id, at, "done")
			seedStep(t, m, id, 0, "code review", at, 1000, "done", &[4]int{1, 1, 1, 1}, fptr(0.25))
			seedChat(t, m, id, at, 1000, fptr(0.5))
		}
		d, err := m.stats(context.Background(), statsNow, statsZone, r)
		if err != nil {
			t.Fatal(err)
		}
		if d.RunsTotal != 2 || len(d.Steps) != 2 || d.Steps[0].Count != 2 || d.Steps[1].Name != "Chat answers" || d.Steps[1].Count != 2 {
			t.Fatalf("%s: runs %d, steps %+v", r.Key, d.RunsTotal, d.Steps)
		}
		if d.Total.Cost() != "$1.50" {
			t.Errorf("%s: total %s", r.Key, d.Total.Cost())
		}
		checkBuckets(t, r, d)
	}
}

func TestStatsNumbers(t *testing.T) {
	m := openStatsDB(t)
	tok := &[4]int{10, 1, 5, 2}
	// 20 code review steps of 100..2000 ms: 18 priced, one codex (tokens, no price), one with no report
	for i := 1; i <= 20; i++ {
		id, at := fmt.Sprintf("r%02d", i), statsNow.Add(-time.Duration(i)*time.Hour)
		outcome, status := "done", "done"
		switch i {
		case 1, 2:
			outcome, status = "failed", "failed"
		case 3:
			outcome, status = "cancelled", "cancelled"
		}
		seedRun(t, m, id, at, outcome)
		switch i {
		case 19:
			seedStep(t, m, id, 0, "code review", at, int64(i*100), status, tok, nil)
			seedModel(t, m, id, 0, "codex default", nil)
		case 20:
			seedStep(t, m, id, 0, "code review", at, int64(i*100), status, nil, nil)
		default:
			seedStep(t, m, id, 0, "code review", at, int64(i*100), status, tok, fptr(0.10))
			seedModel(t, m, id, 0, "claude-opus", fptr(0.08))
			seedModel(t, m, id, 0, "claude-haiku", fptr(0.02))
		}
	}
	seedStep(t, m, "r04", 1, "zeta custom", statsNow.Add(-time.Hour), 500, "done", tok, fptr(0.01))
	seedStep(t, m, "r04", 2, "reconciliation", statsNow.Add(-time.Hour), 500, "done", tok, fptr(0.02))
	seedStep(t, m, "r04", 3, "security review", statsNow.Add(-time.Hour), 500, "failed", nil, nil)
	seedChat(t, m, "c1", statsNow.Add(-time.Minute), 3000, fptr(0.05))
	seedChat(t, m, "c2", statsNow.Add(-2*time.Minute), 1000, fptr(0.05))

	r := parseRange("7d")
	d, err := m.stats(context.Background(), statsNow, statsZone, r)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, s := range d.Steps {
		names = append(names, s.Name)
	}
	if got := strings.Join(names, ","); got != "code review,security review,reconciliation,zeta custom,Chat answers" {
		t.Fatalf("order %s", got)
	}
	cr := d.Steps[0]
	// nearest rank: ceil(20 × 0.95) = 19th of 100..2000 ms
	if cr.Count != 20 || cr.Failures != 2 || cr.Avg() != 1050 || cr.P95 != 1900 || cr.In != 190 || cr.Out != 19 || cr.Cache != 133 {
		t.Errorf("code review %+v avg %d", cr, cr.Avg())
	}
	if got := cr.Cost(); got != "$1.80 + 2 cost unknown" {
		t.Errorf("code review cost %q", got)
	}
	if got := d.Steps[1].Cost(); got != "cost unknown" || d.Steps[1].Failures != 1 {
		t.Errorf("security review %q %+v", got, d.Steps[1])
	}
	if ch := d.Steps[4]; ch.Count != 2 || ch.Avg() != 2000 || ch.P95 != 3000 || ch.Cost() != "$0.10" {
		t.Errorf("chat %+v", ch)
	}
	tot := d.Total
	if tot.Count != 25 || tot.Failures != 3 || tot.Cost() != "$1.93 + 3 cost unknown" || tot.P95 != 2000 {
		t.Errorf("total %+v cost %s", tot, tot.Cost())
	}
	if d.RunsTotal != 20 || d.RunsDone != 17 || d.RunsFailed != 2 || d.RunsCancelled != 1 {
		t.Errorf("runs %d %d %d %d", d.RunsTotal, d.RunsDone, d.RunsFailed, d.RunsCancelled)
	}
	var models []string
	for _, s := range d.Models {
		models = append(models, s.Name+" "+s.Cost())
	}
	if got := strings.Join(models, ","); got != "claude-opus $1.44,claude-haiku $0.36,codex default cost unknown" {
		t.Errorf("models %s", got)
	}
	checkBuckets(t, r, d)
	for _, r := range statsRanges {
		d, err := m.stats(context.Background(), statsNow, statsZone, r)
		if err != nil {
			t.Fatal(err)
		}
		checkBuckets(t, r, d)
	}
}

func TestStatsBucketLabels(t *testing.T) {
	bs := buckets(statsNow, statsZone, parseRange("1h")) // 15:30–16:30 local
	if len(bs) != 13 || bs[1].lo.In(statsZone).Format("15:04") != "15:35" {
		t.Fatalf("%d buckets, second at %v", len(bs), bs[1].lo)
	}
	if got := bucketTitle(bs[1], statsZone); got != "Thu 3 Dec 15:35–15:40" {
		t.Errorf("title %q", got)
	}
	bs = buckets(statsNow, statsZone, parseRange("90d"))
	for _, b := range bs[1:] {
		if l := b.lo.In(statsZone); l.Weekday() != time.Monday || l.Hour() != 0 {
			t.Errorf("week bucket starts %v", l)
		}
	}
	c := newChart("bar-runs", "Runs", bs, statsZone, parseRange("90d"), make([]float64, len(bs)), 1, make([]string, len(bs)), func(v float64) string { return fmt.Sprint(v) })
	if len(c.YTicks) != 1 || c.YTicks[0].Label != "1" || len(c.XTicks) > 8 || c.Bars[0].H != 0 {
		t.Errorf("all-zero chart %+v", c)
	}
}

func TestStatsReadDuringWrite(t *testing.T) {
	m := openStatsDB(t)
	tx, err := m.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO ai_runs (run_id, repo, number, head_sha, attempt, started_at, finished_at, outcome, app_version)
VALUES ('x', 'o/r', 1, 'abc', 1, 'a', 'a', 'done', 'test')`); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	var n int
	if err := m.ro.QueryRowContext(ctx, "SELECT COUNT(*) FROM ai_runs").Scan(&n); err != nil || n != 0 {
		t.Fatalf("read during write: %d %v", n, err)
	}
}

func statsPage(t *testing.T, m *metricsDB, path string) (int, string) {
	t.Helper()
	q := newReviewQueue(0, workflow{}, resultStore{dir: t.TempDir()})
	q.metrics = m
	rec := serve(config{}, "myreview.json", newPoller(nil, nil, noLogin), q, localReq(http.MethodGet, path, ""))
	return rec.Code, rec.Body.String()
}

func TestStatsHandler(t *testing.T) {
	m := openStatsDB(t)
	if code, body := statsPage(t, m, "/stats?range=1h"); code != 200 || !strings.Contains(body, "<p>No AI activity in this range.</p>") ||
		!strings.Contains(body, `<a href="/stats?range=1h" aria-current="page">1h</a>`) {
		t.Errorf("empty: %d %s", code, body)
	}
	for _, path := range []string{"/stats", "/stats?range=bogus"} {
		if _, body := statsPage(t, m, path); !strings.Contains(body, `<a href="/stats?range=7d" aria-current="page">7d</a>`) ||
			strings.Count(body, "aria-current") != 1 {
			t.Errorf("%s: not 7d: %s", path, body)
		}
	}
	at := time.Now().Add(-10 * time.Minute)
	seedRun(t, m, "r1", at, "done")
	seedStep(t, m, "r1", 0, "code review", at, 1000, "done", &[4]int{10, 1, 5, 2}, fptr(0.42))
	seedStep(t, m, "r1", 1, "security review", at, 1000, "done", nil, nil)
	seedModel(t, m, "r1", 0, "claude-opus", fptr(0.42))
	code, body := statsPage(t, m, "/stats?range=1h")
	for _, want := range []string{"Total cost: $0.42 &#43; 1 cost unknown", `<th scope="row">code review</th>`, `role="img"`,
		`class="bar-cost"`, `class="bar-runs"`, "1 run</title>", "Review steps only; chat answers do not report models."} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if code != 200 || strings.Contains(body, "style=") || strings.Contains(body, "No AI activity") {
		t.Errorf("page %d %s", code, body)
	}
}

func TestStatsUnavailable(t *testing.T) {
	code, body := statsPage(t, nil, "/stats")
	if code != 200 || !strings.Contains(body, "Statistics are unavailable: metrics.db could not be opened. See myreview.log.") {
		t.Errorf("%d %s", code, body)
	}
	m, err := openMetricsDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m.close(time.Second)
	if code, body := statsPage(t, m, "/stats"); code != 200 || !strings.Contains(body, "Could not read metrics.db.") {
		t.Errorf("closed: %d %s", code, body)
	}
}

func TestDashboardStatisticsLink(t *testing.T) {
	body := get(t, config{}, "myreview.json", "/").Body.String()
	if !strings.Contains(body, `<a class="settings-link" href="/stats">Statistics</a><a class="settings-link" href="/settings">Settings</a>`) {
		t.Error("no Statistics link before Settings")
	}
}
