package main

import (
	"cmp"
	"context"
	_ "embed"
	"fmt"
	"html/template"
	"math"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"
)

//go:embed stats.html
var statsHTML string

var statsTmpl = template.Must(template.New("stats").Funcs(template.FuncMap{"ms": formatMs, "tok": formatTokens}).Parse(statsHTML))

// statsRange is a preset of the Statistics page: the range length and the chart bucket.
type statsRange struct {
	Key    string
	dur    time.Duration
	bucket time.Duration // sub-day buckets; 24h: local days; 7*24h: local weeks from Monday
}

const oneDay = 24 * time.Hour

var statsRanges = []statsRange{
	{"90d", 90 * oneDay, 7 * oneDay}, {"60d", 60 * oneDay, 7 * oneDay}, {"30d", 30 * oneDay, oneDay}, {"14d", 14 * oneDay, oneDay},
	{"7d", 7 * oneDay, oneDay}, {"1d", oneDay, time.Hour}, {"12h", 12 * time.Hour, time.Hour}, {"6h", 6 * time.Hour, 30 * time.Minute},
	{"3h", 3 * time.Hour, 15 * time.Minute}, {"1h", time.Hour, 5 * time.Minute},
}

// parseRange returns the preset named s, or 7d.
func parseRange(s string) statsRange {
	if i := slices.IndexFunc(statsRanges, func(r statsRange) bool { return r.Key == s }); i >= 0 {
		return statsRanges[i]
	}
	return statsRanges[4]
}

// statsBounds is [since, until) for now: until is now + 1 s so rows from this second count.
func statsBounds(now time.Time, r statsRange) (since, until time.Time) {
	return now.Add(-r.dur), now.Add(time.Second)
}

type bucket struct{ lo, hi time.Time }

// buckets splits [since, until) into r's buckets aligned to the local clock in loc; the first is clipped to
// since and the last ends at until.
func buckets(now time.Time, loc *time.Location, r statsRange) []bucket {
	since, until := statsBounds(now, r)
	var bs []bucket
	for lo := since; lo.Before(until); {
		hi := nextEdge(lo.In(loc), r.bucket)
		if !hi.Before(until) {
			hi = until
		}
		bs = append(bs, bucket{lo, hi})
		lo = hi
	}
	return bs
}

// nextEdge is the first bucket edge after t, in t's location. Days and weeks use time.Date, so a day over a
// DST change is 23 or 25 h long.
func nextEdge(t time.Time, step time.Duration) time.Time {
	y, m, d := t.Date()
	switch step {
	case oneDay:
		return time.Date(y, m, d+1, 0, 0, 0, 0, t.Location())
	case 7 * oneDay:
		return time.Date(y, m, d+7-(int(t.Weekday())+6)%7, 0, 0, 0, 0, t.Location())
	}
	_, off := t.Zone()
	s, st := t.Unix()+int64(off), int64(step/time.Second) // local wall seconds
	return time.Unix(s-s%st+st-int64(off), 0).In(t.Location())
}

// statsRow is one row of the Steps or By model table: sums over the rows of one group.
type statsRow struct {
	Name            string
	Count, Failures int
	wallSum, P95    int64
	In, Out, Cache  int64
	USD             float64
	Priced, Unknown int // rows with cost_usd set or NULL
	chat            bool
}

func (s statsRow) Avg() int64 {
	if s.Count == 0 {
		return 0
	}
	return s.wallSum / int64(s.Count)
}

func (s statsRow) Cost() string { return costText(s.USD, s.Priced, s.Unknown) }

// costText renders known dollars plus " + N cost unknown"; with no priced row it is "cost unknown", never $0.00.
func costText(usd float64, priced, unknown int) string {
	if unknown == 0 {
		return formatCost(usd)
	}
	if priced == 0 {
		return "cost unknown"
	}
	return fmt.Sprintf("%s + %d cost unknown", formatCost(usd), unknown)
}

// statsView is the template data of both Statistics views: the header and Data (statsData or reviewData).
type statsView struct {
	Ranges     []statsRange
	Range      string
	View, Path string // "ai" or "reviews", and its path
	Msg        string // unavailable or error message instead of the page body
	Data       any
}

type statsData struct {
	Empty bool

	RunsTotal, RunsDone, RunsFailed, RunsCancelled int
	Steps                                          []statsRow // in table order, chat answers last
	Total                                          statsRow
	Models                                         []statsRow
	CostChart, RunsChart                           statsChart

	bucketUSD  []float64 // per bucket, for tests
	bucketRuns []int
	edges      []bucket
}

var statsStepOrder = append(slices.Clip(stepOrder), "reconciliation", "validation")

// stats reads the summary of [now−r, now] from the read-only pool. Every table counts rows by its own started_at.
func (m *metricsDB) stats(ctx context.Context, now time.Time, loc *time.Location, r statsRange) (statsData, error) {
	d := statsData{}
	s, u := statsBounds(now, r)
	since, until := dbTime(s), dbTime(u)
	if err := m.ro.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(outcome='done'),0), COALESCE(SUM(outcome='failed'),0),
  COALESCE(SUM(outcome='cancelled'),0) FROM ai_runs WHERE started_at >= ? AND started_at < ?`, since, until).
		Scan(&d.RunsTotal, &d.RunsDone, &d.RunsFailed, &d.RunsCancelled); err != nil {
		return d, err
	}
	// p95 is nearest rank: the row at rank ceil(n*95/100), per group (rn, cnt) and over all rows (rt, nt).
	rows, err := m.ro.QueryContext(ctx, `WITH r AS (
  SELECT 0 AS chat, step AS name, status, wall_ms, input_tokens AS i, output_tokens AS o, cache_read_tokens AS cr,
    cache_write_tokens AS cw, cost_usd AS c FROM ai_steps WHERE started_at >= ? AND started_at < ?
  UNION ALL
  SELECT 1, '', status, wall_ms, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, cost_usd
    FROM ai_chat_answers WHERE started_at >= ? AND started_at < ?
), n AS (SELECT *, ROW_NUMBER() OVER (PARTITION BY chat, name ORDER BY wall_ms) AS rn, COUNT(*) OVER (PARTITION BY chat, name) AS cnt,
    ROW_NUMBER() OVER (ORDER BY wall_ms) AS rt, COUNT(*) OVER () AS nt FROM r)
SELECT chat, name, COUNT(*), SUM(status = 'failed'), SUM(wall_ms), MAX(CASE WHEN rn = (cnt*95+99)/100 THEN wall_ms END),
  MAX(CASE WHEN rt = (nt*95+99)/100 THEN wall_ms END), COALESCE(SUM(i),0), COALESCE(SUM(o),0), COALESCE(SUM(cr),0) + COALESCE(SUM(cw),0),
  TOTAL(c), COUNT(c), SUM(c IS NULL)
FROM n GROUP BY chat, name`, since, until, since, until)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var s statsRow
		var p95all *int64
		if err := rows.Scan(&s.chat, &s.Name, &s.Count, &s.Failures, &s.wallSum, &s.P95, &p95all, &s.In, &s.Out, &s.Cache,
			&s.USD, &s.Priced, &s.Unknown); err != nil {
			return d, err
		}
		if s.chat {
			s.Name = "Chat answers"
		}
		t := &d.Total
		t.Count, t.Failures, t.wallSum, t.In, t.Out, t.Cache = t.Count+s.Count, t.Failures+s.Failures, t.wallSum+s.wallSum, t.In+s.In, t.Out+s.Out, t.Cache+s.Cache
		t.USD, t.Priced, t.Unknown = t.USD+s.USD, t.Priced+s.Priced, t.Unknown+s.Unknown
		if p95all != nil {
			t.P95 = *p95all
		}
		d.Steps = append(d.Steps, s)
	}
	if err := rows.Err(); err != nil {
		return d, err
	}
	d.Total.Name = "Total"
	rank := func(s statsRow) int {
		if s.chat {
			return len(statsStepOrder) + 1
		}
		return stepRank(s.Name)
	}
	slices.SortFunc(d.Steps, func(a, b statsRow) int { return cmp.Or(cmp.Compare(rank(a), rank(b)), strings.Compare(a.Name, b.Name)) })
	if d.Empty = d.RunsTotal == 0 && len(d.Steps) == 0; d.Empty {
		return d, nil
	}

	rows, err = m.ro.QueryContext(ctx, `SELECT m.model, COALESCE(SUM(m.input_tokens),0), COALESCE(SUM(m.output_tokens),0),
  COALESCE(SUM(m.cache_read_tokens),0) + COALESCE(SUM(m.cache_write_tokens),0), TOTAL(m.cost_usd), COUNT(m.cost_usd), SUM(m.cost_usd IS NULL)
FROM ai_step_models m JOIN ai_steps s ON s.run_id = m.run_id AND s.seq = m.seq
WHERE s.started_at >= ? AND s.started_at < ? GROUP BY m.model ORDER BY TOTAL(m.cost_usd) DESC, m.model`, since, until)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var s statsRow
		if err := rows.Scan(&s.Name, &s.In, &s.Out, &s.Cache, &s.USD, &s.Priced, &s.Unknown); err != nil {
			return d, err
		}
		d.Models = append(d.Models, s)
	}
	if err := rows.Err(); err != nil {
		return d, err
	}

	d.edges = buckets(now, loc, r)
	var vals []string
	var args []any
	for i, b := range d.edges {
		vals = append(vals, "(?,?,?)")
		args = append(args, i, dbTime(b.lo), dbTime(b.hi))
	}
	rows, err = m.ro.QueryContext(ctx, `WITH b(i, lo, hi) AS (VALUES `+strings.Join(vals, ",")+`),
c AS (SELECT started_at, cost_usd FROM ai_steps UNION ALL SELECT started_at, cost_usd FROM ai_chat_answers)
SELECT b.i, TOTAL(c.cost_usd), COUNT(c.cost_usd), COUNT(c.started_at) - COUNT(c.cost_usd),
  (SELECT COUNT(*) FROM ai_runs r WHERE r.started_at >= b.lo AND r.started_at < b.hi)
FROM b LEFT JOIN c ON c.started_at >= b.lo AND c.started_at < b.hi GROUP BY b.i ORDER BY b.i`, args...)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	var titles []string
	for rows.Next() {
		var i, priced, unknown, runs int
		var usd float64
		if err := rows.Scan(&i, &usd, &priced, &unknown, &runs); err != nil {
			return d, err
		}
		d.bucketUSD, d.bucketRuns = append(d.bucketUSD, usd), append(d.bucketRuns, runs)
		titles = append(titles, fmt.Sprintf("%s · %s · %s", bucketTitle(d.edges[i], loc), costText(usd, priced, unknown), plural(runs, "run")))
	}
	if err := rows.Err(); err != nil {
		return d, err
	}
	runs := make([]float64, len(d.bucketRuns))
	for i, n := range d.bucketRuns {
		runs[i] = float64(n)
	}
	d.CostChart = newChart("bar-cost", "Cost per bucket, "+r.Key, d.edges, loc, r, d.bucketUSD, 0.01, titles, formatCost)
	d.RunsChart = newChart("bar-runs", "Runs per bucket, "+r.Key, d.edges, loc, r, runs, 1, titles, func(v float64) string { return fmt.Sprint(int(v)) })
	return d, nil
}

// stepRank is a step's place in the tables: statsStepOrder, then any other step.
func stepRank(name string) int {
	if i := slices.Index(statsStepOrder, name); i >= 0 {
		return i
	}
	return len(statsStepOrder)
}

func bucketTitle(b bucket, loc *time.Location) string {
	lo, hi := b.lo.In(loc), b.hi.In(loc)
	end := hi.Format("15:04")
	if hi.YearDay() != lo.YearDay() || hi.Sub(lo) >= oneDay {
		end = hi.Format("Mon 2 Jan 15:04")
	}
	return lo.Format("Mon 2 Jan 15:04") + "–" + end
}

// statsChart is the geometry of one bar chart in viewBox units; the template only prints it.
type statsChart struct {
	Class, Label string // bar class and aria-label
	Stacked      bool   // bars are split into Segs; the SVG carries the event patterns
	Bars         []chartBar
	YTicks       []chartTick // gridlines above 0
	XTicks       []chartTick
}

type chartBar struct {
	X, W, Y, H float64 // the hit rect spans X, W; H 0: no bar
	BX, BW     float64 // the bar, with a gap to its neighbours
	Title      string
	Segs       []chartSeg // stacked charts: the bar's parts, bottom to top
}

type chartSeg struct {
	Class string
	Y, H  float64
}

// stackBars splits each bar of c, drawn from the totals of parts, in proportion to its parts, bottom to top.
func stackBars(c *statsChart, classes [3]string, parts [][3]int) {
	c.Stacked = true
	for i := range c.Bars {
		b := &c.Bars[i]
		total := parts[i][0] + parts[i][1] + parts[i][2]
		y := b.Y + b.H
		for k, n := range parts[i] {
			if n == 0 || b.H == 0 {
				continue
			}
			h := b.H * float64(n) / float64(total)
			y -= h
			b.Segs = append(b.Segs, chartSeg{classes[k], y, h})
		}
	}
}

type chartTick struct {
	Pos   float64
	Label string
}

// Chart viewBox: 720 × 180, plot area from chartL to chartR and chartT to chartB.
const chartL, chartR, chartT, chartB = 56.0, 712.0, 10.0, 156.0

// newChart lays out one bar per bucket on a time axis; minStep is the smallest gridline step (1 run, $0.01).
func newChart(class, ariaLabel string, bs []bucket, loc *time.Location, r statsRange, vals []float64, minStep float64, titles []string, label func(float64) string) statsChart {
	c := statsChart{Class: class, Label: ariaLabel}
	if len(bs) == 0 {
		return c
	}
	top := max(slices.Max(vals), minStep)
	step := max(niceStep(top/2), minStep)
	ymax := step * math.Ceil(top/step-1e-9)
	y := func(v float64) float64 { return chartB - v/ymax*(chartB-chartT) }
	for v := step; v <= ymax+1e-9; v += step {
		c.YTicks = append(c.YTicks, chartTick{y(v), label(v)})
	}
	since, span := bs[0].lo, bs[len(bs)-1].hi.Sub(bs[0].lo).Seconds()
	x := func(t time.Time) float64 { return chartL + t.Sub(since).Seconds()/span*(chartR-chartL) }
	for i, b := range bs {
		bar := chartBar{X: x(b.lo), W: x(b.hi) - x(b.lo), Title: titles[i]}
		if vals[i] > 0 {
			gap := min(1, bar.W/4)
			bar.BX, bar.BW, bar.Y, bar.H = bar.X+gap, bar.W-2*gap, y(vals[i]), chartB-y(vals[i])
		}
		c.Bars = append(c.Bars, bar)
	}
	layout := "15:04"
	switch r.bucket {
	case oneDay:
		layout = "Mon 2"
	case 7 * oneDay:
		layout = "2 Jan"
	}
	// at most 8 labels, counted back from the last bucket, whose start is on the clock; the clipped first one has none
	k := (len(bs) + 7) / 8
	for i := len(bs) - 1; i >= 1; i -= k {
		if p := x(bs[i].lo); p <= chartR-20 { // a label at the right edge would be cut off
			c.XTicks = append(c.XTicks, chartTick{p, bs[i].lo.In(loc).Format(layout)})
		}
	}
	return c
}

// niceStep rounds v up to 1, 2 or 5 times a power of ten.
func niceStep(v float64) float64 {
	p := math.Pow(10, math.Floor(math.Log10(v)))
	for _, f := range []float64{1, 2, 5} {
		if v <= f*p*(1+1e-9) {
			return f * p
		}
	}
	return 10 * p
}

func registerStats(mux *http.ServeMux, q *reviewQueue) {
	// page serves one view; the unavailable and error branch is shared.
	page := func(view, path string, load func(ctx context.Context, m *metricsDB, rg statsRange) (any, error)) {
		mux.HandleFunc("GET "+path, func(w http.ResponseWriter, r *http.Request) {
			rg := parseRange(r.URL.Query().Get("range"))
			p := statsView{Ranges: statsRanges, Range: rg.Key, View: view, Path: path}
			if q.metrics == nil {
				p.Msg = "Statistics are unavailable: metrics.db could not be opened. See myreview.log."
			} else {
				ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
				defer cancel()
				var err error
				if p.Data, err = load(ctx, q.metrics, rg); err != nil {
					fmt.Fprintln(os.Stderr, "metrics.db: statistics:", err)
					p.Msg = "Could not read metrics.db."
				}
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			statsTmpl.Execute(w, p)
		})
	}
	page("ai", "/stats", func(ctx context.Context, m *metricsDB, rg statsRange) (any, error) {
		return m.stats(ctx, time.Now(), time.Local, rg)
	})
	page("reviews", "/stats/reviews", func(ctx context.Context, m *metricsDB, rg statsRange) (any, error) {
		return m.reviewStats(ctx, time.Now(), time.Local, rg)
	})
}

// reviewData is the Your reviews view: sums over the counted review_submissions rows (uncertain = 0).
type reviewData struct {
	Empty                                    bool
	Total, Approvals, Changes, Comments, PRs int
	Timed                                    int    // rows with seconds_to_submit set
	Median, P95                              string // formatted, "—" with no timed rows
	Checked, Points, Own, Replies            int
	Steps                                    []reviewStep // in table order
	StepTotal                                reviewStep
	Outcomes                                 []outcomeRow // nil: no review_comment_outcomes rows in the range
	OutcomeTotal                             outcomeRow
	Risks                                    []riskRow
	EventChart, UsedChart                    statsChart

	bucketEvents    [][3]int // per bucket: approve, request changes, comment; for tests
	bucketSuggested []int
	bucketUsed      []int
}

type reviewStep struct {
	Name                          string
	Suggested, Accepted, Modified int
}

func (s reviewStep) Used() string { return share(s.Accepted+s.Modified, s.Suggested) }

type outcomeRow struct {
	Name                                    string
	Points, Accepted, Modified, NotAccepted int
	Useful, NotUseful, NoMark               int
}

func (o outcomeRow) Share() string { return share(o.Useful, o.Useful+o.NotUseful) }

type riskRow struct {
	Name    string
	Reviews int
	Median  string
}

func (d reviewData) Checking() string { return share(d.Checked, d.Points) }

// share is n/of as a whole percent, "—" when of is 0.
func share(n, of int) string {
	if of == 0 {
		return "—"
	}
	return fmt.Sprintf("%.0f%%", 100*float64(n)/float64(of))
}

// secsText renders whole seconds of a median or p95, "—" for none.
func secsText(secs *float64) string {
	if secs == nil {
		return "—"
	}
	return formatMs(int64(*secs) * 1000)
}

// reviewRange is the counted submits of [?, ?): the first CTE of every review_submissions query.
const reviewRange = `WITH s AS (SELECT * FROM review_submissions WHERE submitted_at >= ? AND submitted_at < ? AND uncertain = 0)`

// reviewStats reads the Your reviews summary of [now−r, now] from the read-only pool. review_comment_outcomes
// rows count by their own submitted_at, the latest submit that wrote them.
func (m *metricsDB) reviewStats(ctx context.Context, now time.Time, loc *time.Location, r statsRange) (reviewData, error) {
	d := reviewData{}
	s, u := statsBounds(now, r)
	since, until := dbTime(s), dbTime(u)
	if err := m.ro.QueryRowContext(ctx, reviewRange+`
SELECT COUNT(*), COALESCE(SUM(event = 'APPROVE'),0), COALESCE(SUM(event = 'REQUEST_CHANGES'),0), COALESCE(SUM(event = 'COMMENT'),0),
  (SELECT COUNT(*) FROM (SELECT DISTINCT repo, number FROM s)), COUNT(seconds_to_submit),
  COALESCE(SUM(points_checked),0), COALESCE(SUM(points_total),0), COALESCE(SUM(own_comments),0), COALESCE(SUM(replies),0) FROM s`, since, until).
		Scan(&d.Total, &d.Approvals, &d.Changes, &d.Comments, &d.PRs, &d.Timed, &d.Checked, &d.Points, &d.Own, &d.Replies); err != nil {
		return d, err
	}
	if d.Empty = d.Total == 0; d.Empty {
		return d, nil
	}

	// Timed rows rank from 1 in their own partition (NULLs apart). Median: the average of rows (n+1)/2 and (n+2)/2,
	// per risk (rn, cnt) and over all rows (rt, nt), whose middle rows can fall in two groups, so they are summed in Go.
	// p95: nearest rank ceil(n*95/100).
	rows, err := m.ro.QueryContext(ctx, reviewRange+`,
n AS (SELECT risk, seconds_to_submit AS secs,
  ROW_NUMBER() OVER (PARTITION BY risk, seconds_to_submit IS NULL ORDER BY seconds_to_submit) AS rn, COUNT(seconds_to_submit) OVER (PARTITION BY risk) AS cnt,
  ROW_NUMBER() OVER (PARTITION BY seconds_to_submit IS NULL ORDER BY seconds_to_submit) AS rt, COUNT(seconds_to_submit) OVER () AS nt FROM s)
SELECT risk, COUNT(*), AVG(CASE WHEN secs IS NOT NULL AND rn IN ((cnt+1)/2, (cnt+2)/2) THEN secs END),
  TOTAL(CASE WHEN secs IS NOT NULL AND rt IN ((nt+1)/2, (nt+2)/2) THEN secs END), COUNT(CASE WHEN secs IS NOT NULL AND rt IN ((nt+1)/2, (nt+2)/2) THEN 1 END),
  MAX(CASE WHEN secs IS NOT NULL AND rt = (nt*95+99)/100 THEN secs END)
FROM n GROUP BY risk`, since, until)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	var midSum float64
	var midN int
	var p95 *float64
	for rows.Next() {
		var risk *string
		var rr riskRow
		var med, p *float64
		var sum float64
		var n int
		if err := rows.Scan(&risk, &rr.Reviews, &med, &sum, &n, &p); err != nil {
			return d, err
		}
		midSum, midN = midSum+sum, midN+n
		if p != nil {
			p95 = p
		}
		rr.Name, rr.Median = "None", secsText(med)
		if risk != nil {
			rr.Name = *risk
		}
		d.Risks = append(d.Risks, rr)
	}
	if err := rows.Err(); err != nil {
		return d, err
	}
	var med *float64
	if midN > 0 {
		v := midSum / float64(midN)
		med = &v
	}
	d.Median, d.P95 = secsText(med), secsText(p95)
	riskRank := func(name string) int {
		if i := slices.Index([]string{"High", "Medium", "Low"}, name); i >= 0 {
			return i
		}
		if name == "None" { // NULL risk
			return 4
		}
		return 3
	}
	slices.SortFunc(d.Risks, func(a, b riskRow) int {
		return cmp.Or(cmp.Compare(riskRank(a.Name), riskRank(b.Name)), strings.Compare(a.Name, b.Name))
	})

	rows, err = m.ro.QueryContext(ctx, reviewRange+`
SELECT c.step, SUM(c.suggested), SUM(c.accepted_as_is), SUM(c.modified)
FROM review_step_counts c JOIN s ON s.id = c.submission_id GROUP BY c.step`, since, until)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var st reviewStep
		if err := rows.Scan(&st.Name, &st.Suggested, &st.Accepted, &st.Modified); err != nil {
			return d, err
		}
		t := &d.StepTotal
		t.Suggested, t.Accepted, t.Modified = t.Suggested+st.Suggested, t.Accepted+st.Accepted, t.Modified+st.Modified
		d.Steps = append(d.Steps, st)
	}
	if err := rows.Err(); err != nil {
		return d, err
	}
	d.StepTotal.Name = "Total"
	slices.SortFunc(d.Steps, func(a, b reviewStep) int {
		return cmp.Or(cmp.Compare(stepRank(a.Name), stepRank(b.Name)), strings.Compare(a.Name, b.Name))
	})

	rows, err = m.ro.QueryContext(ctx, `SELECT step, COUNT(*), SUM(outcome = 'accepted'), SUM(outcome = 'accepted_modified'),
  SUM(outcome = 'not_accepted'), SUM(usefulness IS 'useful'), SUM(usefulness IS 'not_useful'), SUM(usefulness IS NULL)
FROM review_comment_outcomes WHERE submitted_at >= ? AND submitted_at < ? GROUP BY step`, since, until)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	for rows.Next() {
		var o outcomeRow
		if err := rows.Scan(&o.Name, &o.Points, &o.Accepted, &o.Modified, &o.NotAccepted, &o.Useful, &o.NotUseful, &o.NoMark); err != nil {
			return d, err
		}
		t := &d.OutcomeTotal
		t.Points, t.Accepted, t.Modified, t.NotAccepted = t.Points+o.Points, t.Accepted+o.Accepted, t.Modified+o.Modified, t.NotAccepted+o.NotAccepted
		t.Useful, t.NotUseful, t.NoMark = t.Useful+o.Useful, t.NotUseful+o.NotUseful, t.NoMark+o.NoMark
		d.Outcomes = append(d.Outcomes, o)
	}
	if err := rows.Err(); err != nil {
		return d, err
	}
	d.OutcomeTotal.Name = "Total"
	slices.SortFunc(d.Outcomes, func(a, b outcomeRow) int {
		return cmp.Or(cmp.Compare(stepRank(a.Name), stepRank(b.Name)), strings.Compare(a.Name, b.Name))
	})
	return d, d.reviewCharts(ctx, m, now, loc, r, since, until)
}

// reviewCharts reads the per-bucket sums of the counted submits and lays out the two charts.
func (d *reviewData) reviewCharts(ctx context.Context, m *metricsDB, now time.Time, loc *time.Location, r statsRange, since, until string) error {
	edges := buckets(now, loc, r)
	var vals []string
	args := []any{since, until}
	for i, b := range edges {
		vals = append(vals, "(?,?,?)")
		args = append(args, i, dbTime(b.lo), dbTime(b.hi))
	}
	rows, err := m.ro.QueryContext(ctx, reviewRange+`, b(i, lo, hi) AS (VALUES `+strings.Join(vals, ",")+`),
c AS (SELECT submission_id, SUM(suggested) AS sug, SUM(accepted_as_is + modified) AS used FROM review_step_counts
  WHERE submission_id IN (SELECT id FROM s) GROUP BY submission_id)
SELECT b.i, COALESCE(SUM(s.event = 'APPROVE'),0), COALESCE(SUM(s.event = 'REQUEST_CHANGES'),0), COALESCE(SUM(s.event = 'COMMENT'),0),
  COALESCE(SUM(c.sug),0), COALESCE(SUM(c.used),0)
FROM b LEFT JOIN s ON s.submitted_at >= b.lo AND s.submitted_at < b.hi LEFT JOIN c ON c.submission_id = s.id
GROUP BY b.i ORDER BY b.i`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	var titles []string
	var totals, used []float64
	for rows.Next() {
		var i, sug, u int
		var ev [3]int
		if err := rows.Scan(&i, &ev[0], &ev[1], &ev[2], &sug, &u); err != nil {
			return err
		}
		n := ev[0] + ev[1] + ev[2]
		ai := "no AI suggestions"
		pct := 0.0
		if sug > 0 {
			pct = 100 * float64(u) / float64(sug)
			ai = fmt.Sprintf("%d of %d suggestions used (%.0f%%)", u, sug, pct)
		}
		d.bucketEvents, d.bucketSuggested, d.bucketUsed = append(d.bucketEvents, ev), append(d.bucketSuggested, sug), append(d.bucketUsed, u)
		totals, used = append(totals, float64(n)), append(used, pct)
		titles = append(titles, fmt.Sprintf("%s · %s: %d approve, %d request changes, %d comment · %s",
			bucketTitle(edges[i], loc), plural(n, "review"), ev[0], ev[1], ev[2], ai))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	d.EventChart = newChart("", "Reviews per bucket by event, "+r.Key, edges, loc, r, totals, 1, titles, func(v float64) string { return fmt.Sprint(int(v)) })
	stackBars(&d.EventChart, [3]string{"ev-approve", "ev-changes", "ev-comment"}, d.bucketEvents)
	// a share over 100% stretches the axis, as any chart scales to its largest bar
	d.UsedChart = newChart("bar-used", "AI suggestions used per bucket, "+r.Key, edges, loc, r, used, 1, titles, func(v float64) string { return fmt.Sprintf("%.0f%%", v) })
	return nil
}
