package main

import (
	"context"
	"math/rand/v2"
	"slices"
	"testing"
	"time"
)

// orderSetup is a queue that never dispatches, with A (o/r#1) done High human and B (o/r#2) done Low automated.
func orderSetup(t *testing.T) (*reviewQueue, []pullRequest, *time.Time) {
	q := newReviewQueue(0, workflow{}, resultStore{dir: t.TempDir()})
	now := time.Date(2026, 11, 14, 12, 0, 0, 0, time.UTC)
	q.now = func() time.Time { return now }
	q.quietPeriod = 5 * time.Minute
	a, b := hpr(1, "h1"), hpr(2, "h1")
	a.Created, b.Created = day(2), day(1) // B is older, so only the group and risk put A first
	q.jobs[key(1)] = &job{pr: a, seenAt: now, jobStatus: jobStatus{Status: statusDone, HeadSHA: "h1", riskDecision: riskDecision{Recommendation: recHuman, Risk: "High"}}}
	q.jobs[key(2)] = &job{pr: b, seenAt: now, jobStatus: jobStatus{Status: statusDone, HeadSHA: "h1", riskDecision: riskDecision{Recommendation: recAutomated, Risk: "Low"}}}
	return q, []pullRequest{a, b}, &now
}

func order(q *reviewQueue, prs []pullRequest) string {
	s := slices.Clone(prs)
	slices.SortFunc(s, compareRows(q.statuses()))
	return ids(s)
}

func wantOrder(t *testing.T, q *reviewQueue, prs []pullRequest, when string) {
	t.Helper()
	if got := order(q, prs); got != "o/r#1 o/r#2 " {
		t.Errorf("%s: order %q, want A before B", when, got)
	}
}

func TestOrderKeptOnRerun(t *testing.T) {
	q, prs, _ := orderSetup(t)
	wantOrder(t, q, prs, "done")
	q.rerun(key(1))
	wantOrder(t, q, prs, "queued")
	q.jobs[key(1)].Status = statusRunning // as dispatch does
	wantOrder(t, q, prs, "running")
}

func TestOrderKeptOnNewCommit(t *testing.T) {
	q, prs, now := orderSetup(t)
	prs[0].HeadSHA = "h2"
	q.sync(prs, "")
	if !outdated(q, 1) {
		t.Fatal("A not outdated")
	}
	wantOrder(t, q, prs, "outdated")
	*now = now.Add(5 * time.Minute)
	q.sync(prs, "")
	if s := status(q, 1); s != statusQueued {
		t.Fatalf("A is %q after the quiet period, want queued", s)
	}
	wantOrder(t, q, prs, "queued")
}

func TestOrderDeterministic(t *testing.T) {
	var prs []pullRequest
	byRepo := map[string][]pullRequest{}
	review := map[string]jobStatus{}
	sts := []jobStatus{{Status: statusDone, riskDecision: riskDecision{Recommendation: recHuman, Risk: "High"}}, {Status: statusFailed}, {Status: statusQueued}, {}}
	for i := range 12 {
		pr := pullRequest{Repo: []string{"a/b", "o/r"}[i%2], Number: i / 3, Created: day(1 + i%2), Draft: i%5 == 0, Requested: i%4 == 0}
		prs = append(prs, pr)
		byRepo[pr.Repo] = append(byRepo[pr.Repo], pr)
		if st := sts[i%len(sts)]; st.Status != "" {
			review[prKey(pr)] = st
		}
	}
	p := newPoller([]string{"a/b", "o/r"}, (&fakeFetch{prs: byRepo}).fetch, noLogin)
	p.poll(context.Background())
	sorted := func(s []pullRequest) string {
		slices.SortFunc(s, compareRows(review))
		return ids(s)
	}
	want := sorted(p.snapshot().PRs)
	for range 20 {
		s := slices.Clone(prs)
		rand.Shuffle(len(s), func(i, j int) { s[i], s[j] = s[j], s[i] })
		if got := sorted(s); got != want {
			t.Fatalf("shuffled order %q, want %q", got, want)
		}
		if got := sorted(p.snapshot().PRs); got != want {
			t.Fatalf("snapshot order %q, want %q", got, want)
		}
	}
}

func TestEnqueueCarriesLastResult(t *testing.T) {
	q := newReviewQueue(0, workflow{}, resultStore{dir: t.TempDir()})
	q.enqueue(key(1), hpr(1, "h1"))
	if l := q.jobs[key(1)].last; l != nil {
		t.Fatalf("new job carries %+v", l)
	}
	j := q.jobs[key(1)]
	j.jobStatus = jobStatus{Status: statusDone, HeadSHA: "h1", Summary: "s", riskDecision: riskDecision{Recommendation: recHuman, Risk: "High", Rationale: []string{"r"}}}
	want := jobStatus{Status: statusDone, riskDecision: riskDecision{Recommendation: recHuman, Risk: "High"}}
	for _, step := range []string{"done → queued", "queued → queued"} {
		q.enqueue(key(1), hpr(1, "h1"))
		l := q.jobs[key(1)].last
		if l == nil || l.Status != want.Status || l.Recommendation != want.Recommendation || l.Risk != want.Risk || l.Summary != "" || l.Rationale != nil {
			t.Fatalf("%s: carries %+v, want %+v", step, l, want)
		}
	}
	q.jobs[key(1)].jobStatus = jobStatus{Status: statusFailed}
	if q.enqueue(key(1), hpr(1, "h1")); q.jobs[key(1)].last.Status != statusFailed {
		t.Fatalf("failed → queued carries %+v", q.jobs[key(1)].last)
	}
}
