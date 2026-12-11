package main

import (
	"context"
	"os"
	"reflect"
	"strings"
	"testing"
)

// bpr is PR n of o/r on branch baseRef ← headRef, at head commit head and base commit base.
func bpr(n int, head, base, baseRef, headRef string) pullRequest {
	p := hpr(n, head)
	p.BaseSHA, p.BaseRef, p.HeadRef = base, baseRef, headRef
	return p
}

func TestIsOutdated(t *testing.T) {
	done := jobStatus{Status: statusDone, HeadSHA: "h1", BaseSHA: "b1"}
	old := jobStatus{Status: statusDone, HeadSHA: "h1"} // saved before base SHAs were stored
	for _, c := range []struct {
		name    string
		st      jobStatus
		pr      pullRequest
		stacked bool
		want    bool
	}{
		{"current", done, bpr(1, "h1", "b1", "", ""), true, false},
		{"head moved", done, bpr(1, "h2", "b1", "", ""), false, true},
		{"stacked base moved", done, bpr(1, "h1", "b2", "", ""), true, true},
		{"non-stacked base moved", done, bpr(1, "h1", "b2", "", ""), false, false},
		{"old result, stacked base", old, bpr(1, "h1", "b2", "", ""), true, false},
		{"unknown head", done, bpr(1, "", "b2", "", ""), true, false},
		{"queued", jobStatus{Status: statusQueued, HeadSHA: "h0"}, bpr(1, "h1", "b2", "", ""), true, false},
	} {
		if got := isOutdated(c.st, c.pr, c.stacked); got != c.want {
			t.Errorf("%s: isOutdated = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestQueueStackedBaseMoved(t *testing.T) {
	q, f, _ := clockQueue(t, t.TempDir(), 1, 0)
	p1, p2 := bpr(1, "h1", "m1", "main", "s1"), bpr(2, "h2", "h1", "s1", "s2")
	reviewed(t, q, f, 0, p1, p2)
	if st := q.statuses()[key(2)]; st.BaseSHA != "h1" || st.BaseRef != "s1" || st.BasePR != 1 || st.Outdated {
		t.Fatalf("#2 status %+v", st)
	}
	// #1 gets a commit: #2's base moves, its head does not
	p1.HeadSHA, p2.BaseSHA = "h1b", "h1b"
	q.sync([]pullRequest{p1, p2}, "")
	if s := status(q, 2); s != statusQueued && s != statusRunning {
		t.Fatalf("#2 is %s, want requeued", s)
	}
}

// The bottom PR of a stack sits on the default branch, so its moving base is ignored like any non-stacked PR's.
func TestQueueStackBottomBaseMoved(t *testing.T) {
	q, f, _ := clockQueue(t, t.TempDir(), 1, 0)
	p1, p2 := bpr(1, "h1", "m1", "main", "s1"), bpr(2, "h2", "h1", "s1", "s2")
	reviewed(t, q, f, 0, p1, p2)
	p1.BaseSHA = "m2"
	q.sync([]pullRequest{p1, p2}, "")
	if outdated(q, 1) || status(q, 1) != statusDone {
		t.Fatalf("bottom PR with a moved base: %+v", q.statuses()[key(1)])
	}
	idle(t, q, f)
}

// A lower PR's commit during the upper PR's review cancels that run and queues the new base.
func TestQueueStackedBaseMovedWhileRunning(t *testing.T) {
	q, f, _ := clockQueue(t, t.TempDir(), 1, 0)
	p1, p2 := bpr(1, "h1", "m1", "main", "s1"), bpr(2, "h2", "h1", "s1", "s2")
	reviewed(t, q, f, 0, p1)
	q.sync([]pullRequest{p1, p2}, "")
	c := f.next(t)
	p1.HeadSHA, p2.BaseSHA = "h1b", "h1b"
	q.sync([]pullRequest{p1, p2}, "")
	if !waitDone(c.ctx) {
		t.Fatal("running job not cancelled")
	}
	for range 2 { // #1 (new head) and #2 (new base)
		f.next(t).ret <- nil
	}
	waitStatus(t, q, 2, statusDone)
	if st := q.statuses()[key(2)]; st.BaseSHA != "h1b" || st.BasePR != 1 || st.Outdated {
		t.Fatalf("#2 %+v", st)
	}
}

func TestQueueNonStackedBaseMoved(t *testing.T) {
	q, f, _ := clockQueue(t, t.TempDir(), 1, 0)
	p := bpr(1, "h1", "m1", "main", "s1")
	reviewed(t, q, f, 0, p)
	p.BaseSHA = "m2"
	q.sync([]pullRequest{p}, "")
	if outdated(q, 1) || status(q, 1) != statusDone {
		t.Fatalf("non-stacked PR with a moved base: %+v", q.statuses()[key(1)])
	}
	idle(t, q, f)
}

func TestQueueRetargetedAfterMerge(t *testing.T) {
	q, f, _ := clockQueue(t, t.TempDir(), 1, 0)
	p1, p2, p3 := bpr(1, "h1", "m1", "main", "s1"), bpr(2, "h2", "h1", "s1", "s2"), bpr(3, "h3", "h2", "s2", "s3")
	reviewed(t, q, f, 0, p1, p2, p3)
	// #1 is squash-merged: GitHub retargets #2 to main; #3 still sits on #2
	p2.BaseSHA, p2.BaseRef = "m2", "main"
	q.sync([]pullRequest{p2, p3}, "")
	st := q.statuses()[key(2)]
	if !st.Retargeted || status(q, 2) != statusDone || st.RebaseHint() != "Rebase needed: base was retargeted after #1 merged" {
		t.Fatalf("#2 after retarget: %+v, hint %q", st, st.RebaseHint())
	}
	idle(t, q, f)
	// a middle PR merged and its child is retargeted onto another open PR: the base moved too, still no requeue
	q2, f2, _ := clockQueue(t, t.TempDir(), 1, 0)
	reviewed(t, q2, f2, 0, p1, bpr(2, "h2", "h1", "s1", "s2"), p3)
	p3.BaseSHA, p3.BaseRef = "h1", "s1"
	q2.sync([]pullRequest{p1, p3}, "")
	if st := q2.statuses()[key(3)]; !st.Retargeted || !st.Outdated || st.RebaseHint() != "Rebase needed: base was retargeted after #2 merged" {
		t.Fatalf("#3 after retarget onto #1: %+v", st)
	}
	idle(t, q2, f2)
	// the author rebases: a new head clears the hint and requeues as usual
	p2.HeadSHA = "h2b"
	q.sync([]pullRequest{p2, p3}, "")
	st = q.statuses()[key(2)]
	if st.Retargeted || st.RebaseHint() != "" {
		t.Fatalf("#2 after rebase: %+v", st)
	}
	if s := status(q, 2); s != statusQueued && s != statusRunning {
		t.Fatalf("#2 is %s, want requeued", s)
	}
}

func TestRebaseHintRendered(t *testing.T) {
	cfg := config{Repositories: []string{"o/r"}, Concurrency: 2}
	p2 := bpr(2, "h2", "m2", "main", "s2")
	p := newPoller(cfg.Repositories, (&fakeFetch{prs: map[string][]pullRequest{"o/r": {p2}}}).fetch, noLogin)
	p.poll(context.Background())
	q := newReviewQueue(0, workflow{}, resultStore{dir: t.TempDir()})
	if err := os.MkdirAll(q.pending.dir(), 0700); err != nil {
		t.Fatal(err)
	}
	q.jobs[prKey(p2)] = &job{pr: p2, jobStatus: jobStatus{Status: statusDone, HeadSHA: "h2", BaseSHA: "h1", BaseRef: "s1", BasePR: 1, Retargeted: true}}
	hint := "Rebase needed: base was retargeted after #1 merged"
	body := serve(cfg, "myreview.json", p, q, localReq("GET", "/?hidedrafts=0", "")).Body.String()
	mustContain(t, body, `<span class="stack-after rebase-hint">`+hint+`</span>`, `id="rerun-o/r-2"`)
	_, body = details(t, cfg, p, q, "/pr/o/r/2")
	mustContain(t, body, `<p class="alert alert-warning" id="rebase-hint"><span>`+hint+`.`)
	q.jobs[prKey(p2)].BasePR = 0
	_, body = details(t, cfg, p, q, "/pr/o/r/2")
	mustContain(t, body, "Rebase needed: base was retargeted after its parent merged.")
	q.jobs[prKey(p2)].Retargeted = false
	if _, body = details(t, cfg, p, q, "/pr/o/r/2"); strings.Contains(body, "Rebase needed") {
		t.Error("hint shown for a result that is not retargeted")
	}
}

func TestStoreBaseFields(t *testing.T) {
	s := newStore(t)
	st := jobStatus{Status: statusFailed, FailedStep: "code review", Reason: "boom", HeadSHA: "h2", BaseSHA: "h1", BaseRef: "s1", BasePR: 1}
	s.save(storePR, st)
	data, _ := os.ReadFile(s.file(prKey(storePR)))
	mustContain(t, string(data), `"base_sha":"h1"`, `"base_ref":"s1"`, `"base_pr":1`)
	if got, ok := s.load(storePR); !ok || !reflect.DeepEqual(got, st) {
		t.Fatalf("load = %+v, %v; want %+v", got, ok, st)
	}
	// saved before base fields existed: loads with them unknown, and the base rule never marks it outdated
	os.WriteFile(s.file(prKey(storePR)), []byte(`{"repo":"octo/app","number":42,"head_sha":"abc123","status":"failed","failed_step":"code review","reason":"boom"}`), 0600)
	got, ok := s.load(storePR)
	if !ok || got.BaseSHA != "" || got.BaseRef != "" || got.BasePR != 0 {
		t.Fatalf("old format: %+v, %v", got, ok)
	}
	pr := storePR
	pr.HeadSHA, pr.BaseSHA = "abc123", "b9"
	if isOutdated(got, pr, true) {
		t.Error("old result outdated by the base rule")
	}
}

func TestApproveReasonsBaseMoved(t *testing.T) {
	st := jobStatus{Status: statusFailed, FailedStep: "code review", Reason: "boom", HeadSHA: "h1", BaseSHA: "b1", Outdated: true}
	got := approveReasons(bpr(1, "h1", "b2", "", ""), st, true)
	if len(got) == 0 || got[0] != "The results are outdated: the base moved from b1 to b2 since the review." {
		t.Fatalf("approveReasons = %q", got)
	}
}
