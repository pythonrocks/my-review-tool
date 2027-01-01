package main

import (
	"flag"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite the golden files in testdata")

// ageRE matches the PR age in a details page header; it is computed from the current time, so golden ignores it.
var ageRE = regexp.MustCompile(`Age <strong>[0-9]+[mhd]</strong>`)

// withoutAge is page with the PR age replaced by a placeholder.
func withoutAge(page string) string { return ageRE.ReplaceAllString(page, "Age <strong>AGE</strong>") }

// golden compares got with testdata/name, or rewrites it with -update.
func golden(t *testing.T, name, got string) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.MkdirAll("testdata", 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(got), 0644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if withoutAge(got) != withoutAge(string(want)) {
		t.Errorf("%s differs from the golden file:\n%s", name, got)
	}
}

// TestDetailsWithoutGroupsGolden: a result saved before the reconciliation step (no groups, no note) renders
// byte for byte as before it; the golden files were written by the code before group rows existed.
func TestDetailsWithoutGroupsGolden(t *testing.T) {
	h, _, _ := diffSetup(t)
	// tick and untick f0 by hand: its auto-check is used up, so opening it renders and stores as before
	for _, v := range []string{"1", "0"} {
		send(h, http.MethodPost, "/pr/a/b/3/points/f0/checked", url.Values{"checked": {v}})
	}
	for name, path := range map[string]string{"details-list.html": "/pr/a/b/3", "details-diff.html": "/pr/a/b/3?view=diff", "point-f0.html": "/pr/a/b/3/points/f0"} {
		code, body := send(h, http.MethodGet, path, nil)
		if code != http.StatusOK {
			t.Fatalf("GET %s = %d", path, code)
		}
		golden(t, name, body)
	}
}

// TestGoldenIgnoresOnlyAge: the details goldens match a page rendered on any day, and nothing but the age is ignored.
func TestGoldenIgnoresOnlyAge(t *testing.T) {
	want, err := os.ReadFile(filepath.Join("testdata", "details-list.html"))
	if err != nil {
		t.Fatal(err)
	}
	page := string(want)
	if n := len(ageRE.FindAllString(page, -1)); n != 1 {
		t.Fatalf("%d ages in the golden, want 1", n)
	}
	for _, age := range []string{"0m", "5h", "127d"} { // 127d: 100 days after the golden was written
		if later := ageRE.ReplaceAllString(page, "Age <strong>"+age+"</strong>"); withoutAge(later) != withoutAge(page) {
			t.Errorf("age %s reaches the comparison", age)
		}
	}
	if other := strings.Replace(page, "Draft <strong>", "Draft <strong>x", 1); other == page || withoutAge(other) == withoutAge(page) {
		t.Error("a change outside the age is ignored")
	}
}

// withGroups gives doneSetup's a/b#3 two merge groups, computed by mergeGroups as the workflow does:
// g0 is the High security finding f0, the High code review finding f5 at a.go:9 (its primary location), the Low
// f1 on b.go and the point p0 on z.go; g1 is the points p2 and p3. The list is f4, g0, f3, f2, g1.
func withGroups(t *testing.T, j *job) {
	t.Helper()
	j.Findings[0].Severity, j.Findings[0].File, j.Findings[0].Line, j.Findings[0].Title = "High", "a.go", 9, "Sec high"
	j.Points = append(j.Points, pointOfInterest{File: "c.go", Line: 5, Reason: "third"})
	items := reconciliationItems(j.jobStatus)
	groups, err := mergeGroups(items, stepResult{Groups: []mergeGroup{
		{Members: []string{"f1", "f0", "p0", "f5"}, File: "a.go", Line: 9, Title: "Unchecked input", Description: "One root cause.", SuggestedComment: "Validate the input once."},
		{Members: []string{"p3", "p2"}, File: "c.go", Line: 5, Title: "Two points", Description: "Same area."},
	}, Unchanged: []string{"f2", "f3", "f4"}})
	if err != nil {
		t.Fatal(err)
	}
	j.Groups = groups
}

// rowOf is the list row with id in a details page.
func rowOf(t *testing.T, body, id string) string {
	t.Helper()
	i := strings.Index(body, `<li class="point" id="pt-`+id+`">`)
	if i < 0 {
		t.Fatalf("no row %s:\n%s", id, body)
	}
	row, _, _ := strings.Cut(body[i+1:], `<li class="point"`)
	return row
}

func TestDetailsGroups(t *testing.T) {
	h, _, j := pendingSetup(t)
	withGroups(t, j)
	body := pageOf(t, h)
	ids := []string{"f4", "g0", "f3", "f2", "g1"}
	if n := strings.Count(body, `<li class="point" id="pt-`); n != len(ids) {
		t.Errorf("%d rows, want %d:\n%s", n, len(ids), body)
	}
	for i, id := range ids {
		mustContain(t, rowOf(t, body, id), `<span class="point-no">#`+string(rune('1'+i))+`</span>`)
	}
	g0 := rowOf(t, body, "g0")
	mustContain(t, g0,
		// the security severity, the security tag and the security origin survive the merge
		`<span class="point-kind"><span class="badge sev-high">High</span><span class="badge plain tag">security</span></span><span class="point-title" title="Unchecked input">Unchecked input</span><span class="point-loc" title="a.go:9">`,
		`<div class="point-tools"><span class="muted">code review, security review, risk assessment</span>`,
		`<p class="muted">Also at: b.go, z.go</p>`,
		`<details class="merged"><summary>Merged from 4 items</summary>`,
		`<li><span class="muted">Security review</span> <span class="badge sev-high">High</span> <span class="loc">a.go:9</span> <strong>Sec high</strong><p>sec low</p></li>`,
		`<li><span class="muted">Code review</span> <span class="badge sev-high">High</span> <span class="loc">a.go:9</span> <strong>a9</strong><p>a9</p></li>`,
		`<li><span class="muted">Code review</span> <span class="badge sev-low">Low</span> <span class="loc">b.go</span> <strong>whole file</strong><p>whole file</p></li>`,
		`<li><span class="muted">Risk assessment</span> <span class="badge plain kind-point">Point</span> <span class="loc">z.go</span> <strong>second</strong><p>second</p></li>`,
		// one suggested comment: the group's
		"<textarea id=\"ta-g0\" name=\"text\" rows=\"6\" hx-put=\"/pr/a/b/3/drafts/g0\" hx-trigger=\"input changed delay:800ms\" hx-target=\"#es-g0\" hx-swap=\"outerHTML\">\nValidate the input once.</textarea>")
	if strings.Count(g0, "<textarea") != 1 {
		t.Errorf("g0 has not one editor:\n%s", g0)
	}
	g1 := rowOf(t, body, "g1")
	mustContain(t, g1, `<span class="badge plain kind-point">Point</span></span><span class="point-title" title="Two points">`, `<span class="muted">risk assessment</span>`,
		`<p class="muted">Also at: dir/a b#?%.go:7</p>`, `Merged from 2 items`, "\nSame area.</textarea>") // no suggested comment: the description
	if strings.Contains(body, "Merging related items failed") {
		t.Errorf("the page has a note:\n%s", body)
	}
	mustContain(t, body, ">0 of 5 checked<", "What to check <span class=\"pill pill-quiet\">5</span>",
		"<span class=\"verdict-counts\">1 critical, 4 high, 1 low findings · 3 points of interest · 1 security finding</span>") // the counts are of the original items
}

func TestDetailsReconciliationNote(t *testing.T) {
	h, _, j := pendingSetup(t)
	j.ReconciliationNote = "Merging related items failed: timeout. All items are shown."
	body := pageOf(t, h)
	mustContain(t, body, "<p class=\"muted\">Merging related items failed: timeout. All items are shown.</p>\n<section class=\"panel flush\">")
	if strings.Contains(body, `id="pt-g`) || strings.Count(body, `<li class="point" id="pt-`) != 8 {
		t.Errorf("rows changed with the note:\n%s", body)
	}
}

func TestGroupLookups(t *testing.T) {
	h, q, j := pendingSetup(t)
	withGroups(t, j)
	code, body := send(h, http.MethodGet, "/pr/a/b/3/points/g0", nil)
	if code != http.StatusOK {
		t.Fatalf("GET g0 = %d", code)
	}
	mustContain(t, body, `<div class="point-body">`, "Merged from 4 items", `hx-get="/pr/a/b/3/points/g0/excerpt"`, `<a class="point-nav" href="#pt-f4">← Previous</a><a class="point-nav" href="#pt-f3">Next →</a>`)
	for _, id := range []string{"g2", "g01", "g-1", "g"} {
		if code, _ := send(h, http.MethodGet, "/pr/a/b/3/points/"+id, nil); code != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", id, code)
		}
	}
	if code, body := send(h, http.MethodPost, "/pr/a/b/3/points/g0/checked", url.Values{"checked": {"1"}}); code != http.StatusOK || !strings.Contains(body, `id="chk-g0" aria-label="Mark point 2 as checked" checked`) {
		t.Errorf("check g0 = %d %q", code, body)
	}
	if code, _ := send(h, http.MethodPut, "/pr/a/b/3/drafts/g0", url.Values{"text": {"mine"}}); code != http.StatusOK {
		t.Errorf("PUT g0 = %d", code)
	}
	d := q.pending.get("a/b#3").Drafts
	if len(d) != 1 || d[0] != (pendingDraft{ID: "g0", File: "a.go", Line: 9, Commit: "abc123", SourceText: "One root cause.", Text: "mine", Edited: true}) {
		t.Errorf("drafts %+v", d)
	}
}

func TestDiffGroups(t *testing.T) {
	h, _, j := diffSetup(t)
	withGroups(t, j)
	code, body := send(h, http.MethodGet, "/pr/a/b/3?view=diff", nil)
	if code != http.StatusOK {
		t.Fatalf("diff = %d", code)
	}
	// the group sits at its primary location a.go:9; its members have no blocks
	mustContain(t, body, `<a class="mark" href="#d-g0" title="Point 2: Unchecked input">2`, `<div class="inline point" id="d-g0">`, "Merged from 4 items")
	for _, id := range []string{"f0", "f1", "f5", "p0", "p2", "p3"} {
		if strings.Contains(body, `id="d-`+id+`"`) {
			t.Errorf("member %s has a block:\n%s", id, body)
		}
	}
}

func TestReviewSubmitGroup(t *testing.T) {
	h, q, j, fs := submitSetup(t, "")
	withGroups(t, j)
	got := captureReviews(q)
	include(t, h, "g0", "f4")
	if code, body, _ := postReview(h, reviewForm(q, "COMMENT")); code != http.StatusOK {
		t.Fatalf("submit = %d %q", code, body)
	}
	want := []reviewComment{{Path: "dir/a b#?%.go", Line: 7, Side: "RIGHT", Body: "Please fix crit."}, {Path: "a.go", Line: 9, Side: "RIGHT", Body: "Validate the input once."}}
	if len(fs.calls) != 1 || !reflect.DeepEqual(fs.calls[0].Comments, want) {
		t.Fatalf("submitted %+v, want comments %+v", fs.calls, want)
	}
	if len(*got) != 1 {
		t.Fatalf("%d records", len(*got))
	}
	r := (*got)[0]
	steps := map[string]stepCount{}
	for _, c := range r.Steps {
		steps[c.Step] = c
	}
	if r.Total != 5 || steps["reconciliation"] != (stepCount{Step: "reconciliation", Suggested: 1, Accepted: 1}) ||
		steps["code review"] != (stepCount{Step: "code review", Suggested: 1, Accepted: 1}) {
		t.Errorf("record %+v", r)
	}
}
