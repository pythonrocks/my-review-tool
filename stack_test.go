package main

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
)

// spr is an open PR of repo with branch base ← head.
func spr(repo string, n int, base, head string) pullRequest {
	return pullRequest{Repo: repo, Number: n, Title: fmt.Sprintf("PR %d", n), BaseRef: base, HeadRef: head, Created: day(n)}
}

// chain renders a stackInfo as "pos:#a,#b,…".
func chain(s stackInfo) string {
	var ns []string
	for _, m := range s.Members {
		ns = append(ns, fmt.Sprint(m.Number))
	}
	return fmt.Sprintf("%d:%s", s.Pos, strings.Join(ns, ","))
}

func TestStacks(t *testing.T) {
	for _, tc := range []struct {
		name string
		prs  []pullRequest
		want map[int]string // by number in o/r; missing means not in a stack
	}{
		{"four layers, listed top first",
			[]pullRequest{spr("o/r", 4, "s3", "s4"), spr("o/r", 2, "s1", "s2"), spr("o/r", 3, "s2", "s3"), spr("o/r", 1, "main", "s1")},
			map[int]string{1: "1:1,2,3,4", 2: "2:1,2,3,4", 3: "3:1,2,3,4", 4: "4:1,2,3,4"}},
		{"single PR", []pullRequest{spr("o/r", 1, "main", "s1")}, map[int]string{}},
		{"fork: two children of one parent",
			[]pullRequest{spr("o/r", 1, "main", "s1"), spr("o/r", 3, "s1", "x"), spr("o/r", 2, "s1", "y")},
			map[int]string{1: "1:1,2", 2: "2:1,2", 3: "2:1,3"}},
		{"cycle terminates, cut at the lowest number",
			[]pullRequest{spr("o/r", 1, "b", "a"), spr("o/r", 2, "a", "b")},
			map[int]string{1: "1:1,2", 2: "2:1,2"}},
		{"same branch name in another repository",
			[]pullRequest{spr("o/r", 1, "main", "s1"), spr("a/b", 2, "s1", "s2")},
			map[int]string{}},
		{"cross-repository head is no parent",
			[]pullRequest{{Repo: "o/r", Number: 1, BaseRef: "main", HeadRef: "main", CrossRepo: true}, spr("o/r", 2, "main", "s2")},
			map[int]string{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := stacks(tc.prs)
			for _, pr := range tc.prs {
				s, ok := got[prKey(pr)]
				w, want := tc.want[pr.Number]
				if pr.Repo != "o/r" {
					w, want = "", false
				}
				if ok != want || (ok && chain(s) != w) {
					t.Errorf("%s: got %v %q, want %v %q", prKey(pr), ok, chain(s), want, w)
				}
			}
		})
	}
}

func TestGroupStacks(t *testing.T) {
	// sorted order: #9 (alone), #3 (top of stack 1-2-3), #5 (alone), #1, #2
	prs := []pullRequest{spr("o/r", 9, "main", "z"), spr("o/r", 3, "s2", "s3"), spr("o/r", 5, "main", "q"), spr("o/r", 1, "main", "s1"), spr("o/r", 2, "s1", "s2")}
	var got []int
	for _, pr := range groupStacks(prs, stacks(prs)) {
		got = append(got, pr.Number)
	}
	if fmt.Sprint(got) != "[9 1 2 3 5]" {
		t.Errorf("groupStacks = %v, want [9 1 2 3 5]", got)
	}
}

// stackSetup is a dashboard of o/r with the stack #1 ← #2 ← #3 (#3 a draft) and an unrelated, oldest #4; only #2 has a done review.
func stackSetup(t *testing.T) (config, *poller, *reviewQueue) {
	cfg := config{Repositories: []string{"o/r"}, Concurrency: 2}
	prs := []pullRequest{spr("o/r", 1, "main", "s1"), spr("o/r", 2, "s1", "s2"), spr("o/r", 3, "s2", "s3"), spr("o/r", 4, "main", "other")}
	prs[2].Draft = true
	prs[3].Created = day(0) // oldest: it would sort before #1 without #2's done review
	p := newPoller(cfg.Repositories, (&fakeFetch{prs: map[string][]pullRequest{"o/r": prs}}).fetch, noLogin)
	p.poll(context.Background())
	q := newReviewQueue(0, workflow{}, resultStore{dir: t.TempDir()})
	if err := os.MkdirAll(q.pending.dir(), 0700); err != nil {
		t.Fatal(err)
	}
	q.jobs[prKey(prs[1])] = &job{pr: prs[1], jobStatus: jobStatus{Status: statusDone}}
	return cfg, p, q
}

func TestIndexStack(t *testing.T) {
	cfg, p, q := stackSetup(t)
	chip := func(k int) string {
		return fmt.Sprintf(`<span class="badge plain stack-chip" title="Stacked pull request: %d of 3, bottom first">Stack %d/3</span>`, k, k)
	}
	body := serve(cfg, "myreview.json", p, q, localReq("GET", "/?hidedrafts=0", "")).Body.String()
	r4, r1, r2, r3 := strings.Index(body, `id="pr-o/r-4"`), strings.Index(body, `id="pr-o/r-1"`), strings.Index(body, `id="pr-o/r-2"`), strings.Index(body, `id="pr-o/r-3"`)
	// #2's done review (group 3) outranks the unknown #4 (group 4), so the whole stack sorts before #4
	if !(r1 >= 0 && r1 < r2 && r2 < r3 && r3 < r4) {
		t.Errorf("want the stack #1 #2 #3 in order, then #4 (%d %d %d %d)", r1, r2, r3, r4)
	}
	mustContain(t, body, `<tr class="stack-row">`, chip(1), chip(2), chip(3),
		`Stack 2/3</span> <span class="stack-after">review after #1</span>`) // #1 has no done review
	if strings.Contains(body, "review after #2") {
		t.Error("#3 shows review after #2, but #2 has a done review")
	}
	if strings.Count(body, `<tr class="stack-row">`) != 3 {
		t.Errorf("want 3 stack rows:\n%s", body)
	}
	// hide drafts hides #3; the others keep their k/n
	body = serve(cfg, "myreview.json", p, q, localReq("GET", "/", "")).Body.String()
	mustContain(t, body, chip(1), chip(2))
	if strings.Contains(body, chip(3)) || strings.Contains(body, "Stack 1/2") {
		t.Errorf("hidden draft: want chips 1/3 and 2/3 only:\n%s", body)
	}
}

func TestDetailsStackPanel(t *testing.T) {
	cfg, p, q := stackSetup(t)
	_, body := details(t, cfg, p, q, "/pr/o/r/2")
	mustContain(t, body, `<h2 id="stack-title">Stack</h2>`,
		`<li><a id="stack-1" href="/pr/o/r/1"><span class="num">#1</span>PR 1</a> <span class="badge status-not-queued">not queued</span></li>`,
		`<li aria-current="true" class="current"><a id="stack-2" href="/pr/o/r/2"><span class="num">#2</span>PR 2</a> <span class="badge status-done">done: no findings</span> <span class="muted">(this pull request)</span></li>`,
		`<a id="stack-3" href="/pr/o/r/3">`)
	if _, body := details(t, cfg, p, q, "/pr/o/r/4"); strings.Contains(body, "stack-title") {
		t.Error("non-stacked #4 shows a Stack panel")
	}
}
