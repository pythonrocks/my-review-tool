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
			strings.Count(body, "aria-current") != 2 {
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

// seedReview adds a submit; secs < 0 is untimed, risk "" is NULL.
func seedReview(t *testing.T, m *metricsDB, at time.Time, number int, event string, secs int, risk string, uncertain bool, steps ...stepCount) {
	t.Helper()
	r := reviewRecord{SubmittedAt: at, Repo: "o/r", Number: number, HeadSHA: "abc", Event: event, Total: 4, Checked: 3, Own: 1, Replies: 2,
		Risk: risk, Uncertain: uncertain, Steps: steps}
	if secs >= 0 {
		r.OpenedAt = at.Add(-time.Duration(secs) * time.Second)
	}
	if err := m.insertReview(r); err != nil {
		t.Fatal(err)
	}
}

func TestReviewStatsRangeEdges(t *testing.T) {
	for _, r := range statsRanges {
		m := openStatsDB(t)
		since, until := statsBounds(statsNow, r)
		for i, at := range []time.Time{since.Add(-time.Second), since, statsNow, until} { // in: since and now
			seedReview(t, m, at, i, "APPROVE", 60, "High", false)
		}
		seedReview(t, m, statsNow, 9, "COMMENT", 60, "High", true) // uncertain: never counted
		d, err := m.reviewStats(context.Background(), statsNow, statsZone, r)
		if err != nil {
			t.Fatal(err)
		}
		if d.Total != 2 || d.Approvals != 2 || d.Comments != 0 || d.PRs != 2 {
			t.Errorf("%s: %+v", r.Key, d)
		}
	}
}

func TestReviewStatsNumbers(t *testing.T) {
	m := openStatsDB(t)
	at := func(h int) time.Time { return statsNow.Add(-time.Duration(h) * time.Hour) }
	cr := func(s, a, mod int) stepCount { return stepCount{"code review", s, a, mod} }
	// timed 10, 20, 30, 40, 100 s: median 30 s, p95 rank ceil(4.75) = 5 → 100 s
	seedReview(t, m, at(1), 1, "APPROVE", 10, "High", false, cr(4, 2, 1), stepCount{"zeta custom", 0, 1, 0})
	seedReview(t, m, at(2), 1, "REQUEST_CHANGES", 20, "High", false, cr(2, 0, 0), stepCount{"security review", 3, 3, 0})
	seedReview(t, m, at(3), 2, "COMMENT", 30, "Low", false)
	seedReview(t, m, at(4), 3, "APPROVE", 40, "Medium", false)
	seedReview(t, m, at(5), 4, "APPROVE", 100, "Odd", false)
	seedReview(t, m, at(6), 5, "COMMENT", -1, "", false)
	seedReview(t, m, at(1), 6, "COMMENT", 5, "Low", true, cr(9, 9, 9)) // uncertain: changes nothing

	d, err := m.reviewStats(context.Background(), statsNow, statsZone, parseRange("7d"))
	if err != nil {
		t.Fatal(err)
	}
	if d.Total != 6 || d.Approvals != 3 || d.Changes != 1 || d.Comments != 2 || d.PRs != 5 || d.Timed != 5 {
		t.Errorf("totals %+v", d)
	}
	if d.Median != "30s" || d.P95 != "1m 40s" {
		t.Errorf("median %s p95 %s", d.Median, d.P95)
	}
	if d.Checked != 18 || d.Points != 24 || d.Checking() != "75%" || d.Own != 6 || d.Replies != 12 {
		t.Errorf("checking %d/%d %s own %d replies %d", d.Checked, d.Points, d.Checking(), d.Own, d.Replies)
	}
	var steps []string
	for _, s := range append(d.Steps, d.StepTotal) {
		steps = append(steps, fmt.Sprintf("%s %d %d %d %s", s.Name, s.Suggested, s.Accepted, s.Modified, s.Used()))
	}
	if got := strings.Join(steps, ","); got != "code review 6 2 1 50%,security review 3 3 0 100%,zeta custom 0 1 0 —,Total 9 6 1 78%" {
		t.Errorf("steps %s", got)
	}
	var risks []string
	for _, r := range d.Risks {
		risks = append(risks, fmt.Sprintf("%s %d %s", r.Name, r.Reviews, r.Median))
	}
	// High: 10 and 20 → 15 s (even n); None: untimed
	if got := strings.Join(risks, ","); got != "High 2 15s,Medium 1 40s,Low 1 30s,Odd 1 1m 40s,None 1 —" {
		t.Errorf("risks %s", got)
	}
	if d.Outcomes != nil {
		t.Errorf("outcomes without rows: %+v", d.Outcomes)
	}

	// even n overall: add a sixth timed row, 11 s → 10, 11, 20, 30, 40, 100: median (20+30)/2 = 25 s; one untimed row is "—"
	seedReview(t, m, at(7), 7, "APPROVE", 11, "", false)
	if d, _ = m.reviewStats(context.Background(), statsNow, statsZone, parseRange("7d")); d.Median != "25s" || d.P95 != "1m 40s" {
		t.Errorf("even median %s p95 %s", d.Median, d.P95)
	}
	if d, _ = m.reviewStats(context.Background(), statsNow, statsZone, parseRange("1h")); d.Total != 1 { // at(1) is since
		t.Errorf("1h: %+v", d)
	}
}

func TestReviewStatsUntimedAndOutcomes(t *testing.T) {
	m := openStatsDB(t)
	err := m.insertReview(reviewRecord{SubmittedAt: statsNow.Add(-time.Hour), Repo: "o/r", Number: 1, HeadSHA: "abc", Event: "APPROVE", Risk: "High",
		Outcomes: []commentOutcome{
			{"r1", "f0", "code review", "High", true, "accepted", "useful"},
			{"r1", "f1", "code review", "Low", true, "accepted_modified", "not_useful"},
			{"r1", "f2", "code review", "Low", true, "not_accepted", ""},
			{"r1", "p0", "risk assessment", "", false, "accepted", "useful"},
			{"r1", "g0", "reconciliation", "", true, "not_accepted", ""},
		}})
	if err != nil {
		t.Fatal(err)
	}
	d, err := m.reviewStats(context.Background(), statsNow, statsZone, parseRange("1d"))
	if err != nil {
		t.Fatal(err)
	}
	if d.Median != "—" || d.P95 != "—" || d.Timed != 0 || len(d.Risks) != 1 || d.Risks[0].Median != "—" || d.Checking() != "—" {
		t.Errorf("untimed %+v", d)
	}
	var rows []string
	for _, o := range append(d.Outcomes, d.OutcomeTotal) {
		rows = append(rows, fmt.Sprintf("%s %d %d %d %d %d %d %d %s", o.Name, o.Points, o.Accepted, o.Modified, o.NotAccepted, o.Useful, o.NotUseful, o.NoMark, o.Share()))
	}
	want := "code review 3 1 1 1 1 1 1 50%,risk assessment 1 1 0 0 1 0 0 100%,reconciliation 1 0 0 1 0 0 1 —,Total 5 2 1 2 2 1 2 67%"
	if got := strings.Join(rows, ","); got != want {
		t.Errorf("outcomes\n got %s\nwant %s", got, want)
	}
}

func TestReviewStatsHandler(t *testing.T) {
	m := openStatsDB(t)
	code, body := statsPage(t, m, "/stats/reviews?range=1h")
	for _, want := range []string{"<p>No reviews submitted in this range.</p>", "<title>Your reviews — Statistics — myReview</title>",
		`<a href="/stats?range=1h">AI</a><a href="/stats/reviews?range=1h" aria-current="page">Your reviews</a>`,
		`<a href="/stats/reviews?range=1h" aria-current="page">1h</a>`, `<a href="/stats/reviews?range=90d">90d</a>`} {
		if !strings.Contains(body, want) {
			t.Errorf("empty: missing %q", want)
		}
	}
	if code != 200 || strings.Contains(body, `href="/stats?range=90d"`) {
		t.Errorf("empty: %d %s", code, body)
	}
	if _, body := statsPage(t, m, "/stats?range=1h"); !strings.Contains(body,
		`<a href="/stats?range=1h" aria-current="page">AI</a><a href="/stats/reviews?range=1h">Your reviews</a>`) ||
		!strings.Contains(body, "<title>Statistics — myReview</title>") {
		t.Errorf("AI switcher: %s", body)
	}

	seedReview(t, m, time.Now().Add(-10*time.Minute), 1, "APPROVE", 90, "High", false, stepCount{"code review", 2, 1, 0})
	code, body = statsPage(t, m, "/stats/reviews?range=1h")
	for _, want := range []string{"1 total · 1 approvals · 0 change requests · 0 comments · 1 PRs", "Median time to submit 1m 30s · p95 1m 30s (1 of 1 reviews timed)",
		"3 of 4 points checked (75%)", `<th scope="row">code review</th><td class="n">2</td><td class="n">1</td><td class="n">0</td><td class="n">50%</td>`,
		"1 line comments · 2 thread replies", `<a href="/settings"><strong>Collect comment statistics</strong> on in Settings</a>`,
		`<th scope="row">High</th><td class="n">1</td><td class="n">1m 30s</td>`} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if code != 200 || strings.Contains(body, "style=") || strings.Contains(body, "No reviews submitted") {
		t.Errorf("page %d %s", code, body)
	}
}

func TestReviewStatsUnavailable(t *testing.T) {
	code, body := statsPage(t, nil, "/stats/reviews")
	if code != 200 || !strings.Contains(body, "Statistics are unavailable: metrics.db could not be opened. See myreview.log.") ||
		!strings.Contains(body, `aria-current="page">Your reviews</a>`) {
		t.Errorf("%d %s", code, body)
	}
	m, err := openMetricsDB(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	m.close(time.Second)
	if code, body := statsPage(t, m, "/stats/reviews"); code != 200 || !strings.Contains(body, "Could not read metrics.db.") {
		t.Errorf("closed: %d %s", code, body)
	}
}

func TestReviewStatsCharts(t *testing.T) {
	m := openStatsDB(t)
	cr := func(s, a, mod int) stepCount { return stepCount{"code review", s, a, mod} }
	seed := func(m *metricsDB, now time.Time) {
		busy, quiet := now.Add(-10*time.Minute), now.Add(-30*time.Minute) // 16:20 and 16:00 local for statsNow
		seedReview(t, m, busy, 1, "APPROVE", 10, "High", false, cr(4, 2, 1))
		seedReview(t, m, busy, 2, "REQUEST_CHANGES", 10, "High", false, cr(2, 1, 0))
		seedReview(t, m, busy, 3, "COMMENT", 10, "High", false)
		seedReview(t, m, quiet, 4, "COMMENT", 10, "High", false)
		seedReview(t, m, busy, 5, "APPROVE", 10, "High", true, cr(9, 9, 9))                    // uncertain: not in any bucket
		seedReview(t, m, now.Add(-50*time.Hour), 6, "APPROVE", 10, "High", false, cr(1, 2, 0)) // Used over 100%
	}
	seed(m, statsNow)

	for _, r := range statsRanges {
		d, err := m.reviewStats(context.Background(), statsNow, statsZone, r)
		if err != nil {
			t.Fatal(err)
		}
		var n, sug, used int
		for i, ev := range d.bucketEvents {
			n, sug, used = n+ev[0]+ev[1]+ev[2], sug+d.bucketSuggested[i], used+d.bucketUsed[i]
		}
		if n != d.Total || sug != d.StepTotal.Suggested || used != d.StepTotal.Accepted+d.StepTotal.Modified {
			t.Errorf("%s: buckets %d reviews %d/%d used, totals %+v %+v", r.Key, n, used, sug, d.Total, d.StepTotal)
		}
		for i, b := range d.EventChart.Bars {
			var h float64
			for _, s := range b.Segs {
				h += s.H
			}
			if math.Abs(h-b.H) > 1e-9 || (b.H > 0 && math.Abs(b.Segs[0].Y+b.Segs[0].H-chartB) > 1e-9) {
				t.Errorf("%s bucket %d: segments %+v for bar %v", r.Key, i, b.Segs, b.H)
			}
			if d.bucketSuggested[i] == 0 && (d.UsedChart.Bars[i].H != 0 || !strings.HasSuffix(b.Title, " · no AI suggestions")) {
				t.Errorf("%s bucket %d: share bar %v, title %q", r.Key, i, d.UsedChart.Bars[i].H, b.Title)
			}
			if d.UsedChart.Bars[i].H > chartB-chartT+1e-9 {
				t.Errorf("%s bucket %d: share bar %v over the plot", r.Key, i, d.UsedChart.Bars[i].H)
			}
		}
	}

	d, err := m.reviewStats(context.Background(), statsNow, statsZone, parseRange("1h"))
	if err != nil {
		t.Fatal(err)
	}
	var titles []string
	for _, b := range d.EventChart.Bars {
		if !strings.Contains(b.Title, " 0 reviews") {
			titles = append(titles, b.Title)
		}
	}
	want := "Thu 3 Dec 16:00–16:05 · 1 review: 0 approve, 0 request changes, 1 comment · no AI suggestions|" +
		"Thu 3 Dec 16:20–16:25 · 3 reviews: 1 approve, 1 request changes, 1 comment · 4 of 6 suggestions used (67%)"
	if got := strings.Join(titles, "|"); got != want {
		t.Errorf("titles\n got %s\nwant %s", got, want)
	}
	for i, b := range d.EventChart.Bars {
		if b.Title != d.UsedChart.Bars[i].Title {
			t.Errorf("bucket %d: titles differ", i)
		}
	}

	m = openStatsDB(t) // the page uses the real clock
	seed(m, time.Now())
	code, body := statsPage(t, m, "/stats/reviews?range=7d")
	for _, want := range []string{`<pattern id="ev-hatch"`, `<pattern id="ev-dots"`, `<span class="swatch ev-approve"></span>Approve`,
		`<span class="swatch ev-changes"></span>Request changes`, `<span class="swatch ev-comment"></span>Comment`,
		`<rect class="ev-approve"`, `<rect class="ev-changes"`, `<rect class="ev-comment"`, `<rect class="bar-used"`, ">200%</text>"} {
		if !strings.Contains(body, want) {
			t.Errorf("missing %q", want)
		}
	}
	if code != 200 || strings.Contains(body, "style=") || strings.Count(body, "<defs>") != 1 {
		t.Errorf("page %d %s", code, body)
	}
	if _, body := statsPage(t, m, "/stats"); strings.Contains(body, "<defs>") || strings.Contains(body, "ev-") {
		t.Errorf("AI view has event patterns: %s", body)
	}
}
