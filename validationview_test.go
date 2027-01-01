package main

import (
	"net/http"
	"net/url"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// withValidation gives doneSetup's a/b#3 verdicts: f4 valid and rewritten, f5 invalid, f3 unsure and re-graded Low,
// the others valid with their text kept. The Validated rows are f4, f2, f1, f3, f0, p0, p2.
func withValidation(j *job) {
	j.Validation = []validatedIssue{
		{ID: "f4", Verdict: "valid", Reason: "seen", Description: "Crit, short.", SuggestedComment: "Fix it now.", NotChecked: "runtime paths"},
		{ID: "f5", Verdict: "invalid", Reason: "not in the diff"},
		{ID: "f3", Verdict: "unsure", Reason: "maybe guarded", Description: "b3 short", SuggestedComment: "Check b3?", Severity: "Low"},
		{ID: "f2", Verdict: "valid", Reason: "r", Description: "b20", SuggestedComment: "b20"},
		{ID: "f1", Verdict: "valid", Reason: "r", Description: "whole file", SuggestedComment: "whole file"},
		{ID: "f0", Verdict: "valid", Reason: "r", Description: "sec low", SuggestedComment: "sec low"},
	}
}

// allSection is the All findings list of a details page.
func allSection(t *testing.T, body string) string {
	t.Helper()
	_, s, ok := strings.Cut(body, `<h2 class="visually-hidden">All findings</h2>`)
	if !ok {
		t.Fatalf("no All findings list:\n%s", body)
	}
	s, _, _ = strings.Cut(s, "</section>")
	return s
}

func TestValidatedRows(t *testing.T) {
	h, _, j := pendingSetup(t)
	withValidation(j)
	body := pageOf(t, h)
	ids := []string{"f4", "f2", "f1", "f3", "f0", "p0", "p2"}
	if n := strings.Count(body, `<li class="point" id="pt-`); n != len(ids) || strings.Contains(body, `id="pt-f5"`) {
		t.Errorf("%d rows, want %v:\n%s", n, ids, body)
	}
	for i, id := range ids {
		mustContain(t, rowOf(t, body, id), `<span class="point-no">#`+string(rune('1'+i))+`</span>`)
	}
	mustContain(t, rowOf(t, body, "f4"), "\nFix it now.</textarea>", `id="tip-i-f4">Crit, short.</span>`, `<p class="muted not-checked">Not checked: runtime paths</p>`)
	f3 := rowOf(t, body, "f3")
	mustContain(t, f3, `<span class="badge sev-low">Low</span><span class="badge plain verdict verdict-unsure" title="maybe guarded">Unsure</span>`,
		`<p class="muted">Unsure: maybe guarded</p>`, "\nCheck b3?</textarea>")
	if strings.Contains(rowOf(t, body, "f4"), "verdict-") {
		t.Error("a valid row has a verdict badge")
	}
	mustContain(t, body, `What to check <span class="pill pill-quiet">7</span>`, `<a href="?view=all">All findings <span class="pill pill-quiet">8</span></a>`)
}

func TestValidatedDraftPosted(t *testing.T) {
	h, q, j, fs := submitSetup(t, "")
	withValidation(j)
	pageOf(t, h) // reconciles the pending review with the validated rows
	include(t, h, "f4")
	if code, body, _ := postReview(h, reviewForm(q, "COMMENT")); code != http.StatusOK {
		t.Fatalf("submit = %d %q", code, body)
	}
	want := []reviewComment{{Path: "dir/a b#?%.go", Line: 7, Side: "RIGHT", Body: "Fix it now."}}
	if len(fs.calls) != 1 || !reflect.DeepEqual(fs.calls[0].Comments, want) {
		t.Errorf("submitted %+v, want comments %+v", fs.calls, want)
	}
	if code, _ := send(h, http.MethodPost, "/pr/a/b/3/drafts/f5/include", url.Values{"include": {"1"}}); code != http.StatusNotFound {
		t.Errorf("include invalid f5 = %d, want 404", code)
	}
}

func TestValidatedChatItems(t *testing.T) {
	_, _, _, j := doneSetup(t)
	withValidation(j)
	items := chatItems(j.jobStatus)
	if len(items) != 7 || items[0].ID != "f4" || items[0].Description != "Crit, short." || items[0].SuggestedComment != "Fix it now." ||
		items[3].ID != "f3" || items[3].Severity != "Low" {
		t.Errorf("chat items %+v", items)
	}
	if first := chatFirstInput("P", chatPR, j.jobStatus, workspace{}, items, ""); !strings.Contains(first, `"description":"Crit, short."`) || strings.Contains(first, `"f5"`) {
		t.Errorf("chat input %s", first)
	}
}

func TestAllFindings(t *testing.T) {
	h, _, j := pendingSetup(t)
	withValidation(j)
	code, body := send(h, http.MethodGet, "/pr/a/b/3?view=all", nil)
	if code != http.StatusOK {
		t.Fatalf("view=all = %d", code)
	}
	mustContain(t, body, `<a href="?view=all" aria-current="page">All findings`)
	all := allSection(t, body)
	if n := strings.Count(all, `<li class="point all-item"`); n != 8 {
		t.Errorf("%d rows, want 8:\n%s", n, all)
	}
	row := func(id string) string {
		_, r, ok := strings.Cut(all, `id="all-`+id+`"`)
		if !ok {
			t.Fatalf("no row %s:\n%s", id, all)
		}
		r, _, _ = strings.Cut(r, "</li>")
		return r
	}
	mustContain(t, row("f4"), "<p>crit\nsecond line</p>", `title="seen">Valid</span>`) // the original text
	mustContain(t, row("f5"), "<p>a9</p>", `verdict-invalid" title="not in the diff">Invalid</span>`, "not in the diff</p>")
	mustContain(t, row("f3"), "<p>b3</p>", `<span class="badge sev-high">High</span><span class="badge plain verdict verdict-unsure"`)
	for _, id := range []string{"p0", "p2"} {
		if strings.Contains(row(id), "verdict") {
			t.Errorf("point %s has a verdict:\n%s", id, row(id))
		}
	}
	for _, ctl := range []string{"<textarea", "point-check", "/chat?item=", "hx-"} {
		if strings.Contains(all, ctl) {
			t.Errorf("All findings has %q:\n%s", ctl, all)
		}
	}
}

func TestAllFindingsGroupMembers(t *testing.T) {
	h, _, j := pendingSetup(t)
	withGroups(t, j)
	j.Validation = []validatedIssue{
		{ID: "g0", Verdict: "unsure", Reason: "group reason", Description: "G.", SuggestedComment: "G?"},
		{ID: "f4", Verdict: "valid", Reason: "r", Description: "c", SuggestedComment: "c"},
		{ID: "f3", Verdict: "invalid", Reason: "no"},
		{ID: "f2", Verdict: "valid", Reason: "r", Description: "b20", SuggestedComment: "b20"},
	}
	_, body := send(h, http.MethodGet, "/pr/a/b/3?view=all", nil)
	all := allSection(t, body)
	for _, id := range []string{"f0", "f1", "f5"} {
		_, r, _ := strings.Cut(all, `id="all-`+id+`"`)
		r, _, _ = strings.Cut(r, "</li>")
		mustContain(t, r, `title="group reason">Unsure</span>`)
	}
	for _, id := range []string{"p0", "p2", "p3"} {
		_, r, _ := strings.Cut(all, `id="all-`+id+`"`)
		if r, _, _ = strings.Cut(r, "</li>"); strings.Contains(r, "verdict") {
			t.Errorf("point %s has a verdict:\n%s", id, r)
		}
	}
	list := pageOf(t, h)
	mustContain(t, rowOf(t, list, "g0"), `title="group reason">Unsure</span>`, "\nG?</textarea>")
	if strings.Contains(list, `id="pt-f3"`) {
		t.Error("invalid f3 is listed")
	}
}

func TestValidationReloadStatusAll(t *testing.T) {
	h, q, j := pendingSetup(t)
	withValidation(j)
	if code, _, loc := do(h, localReq(http.MethodPost, "/pr/a/b/3/reload", "view=all")); code != http.StatusSeeOther || loc != "/pr/a/b/3?view=all" {
		t.Errorf("reload = %d %q", code, loc)
	}
	old := resultID(q.statuses()["a/b#3"])
	j.Findings[0].Description = "sec low, again"
	code, body := send(h, http.MethodGet, "/pr/a/b/3/status?"+url.Values{"results": {old}, "head": {"abc123"}, "view": {"all"}}.Encode(), nil)
	if code != http.StatusOK || !strings.Contains(body, `<input type="hidden" name="view" value="all">`) {
		t.Errorf("status = %d %s", code, body)
	}
}

func TestValidationNoteShown(t *testing.T) {
	h, _, j := pendingSetup(t)
	j.ValidationNote = "Validating issues failed: timeout. Issues are shown unvalidated."
	body := pageOf(t, h)
	mustContain(t, body, "<p class=\"muted\">Validating issues failed: timeout. Issues are shown unvalidated.</p>\n<section class=\"panel flush\">")
	if strings.Count(body, `<li class="point" id="pt-`) != 8 || strings.Contains(body, "view=all") {
		t.Errorf("rows or tabs changed with the note:\n%s", body)
	}
}

// A result without validation has no All findings tab, and view=all shows its list (the goldens cover the rendering).
func TestAllFindingsWithoutValidation(t *testing.T) {
	h, _, _ := pendingSetup(t)
	list := pageOf(t, h)
	_, all := send(h, http.MethodGet, "/pr/a/b/3?view=all", nil)
	if strings.Contains(list, "All findings") || all != list {
		t.Errorf("view=all without validation differs from the list:\n%s", all)
	}
}

// The security guard of the risk decision applies to the Validated rows: an invalid issue from security review
// (f0, or the group g0 with f0 as a member) stays listed as unsure with the validator's reason; All findings
// keeps the raw verdict.
func TestValidatedSecurityInvalidKept(t *testing.T) {
	h, _, j := pendingSetup(t)
	withValidation(j)
	j.Validation[5] = validatedIssue{ID: "f0", Verdict: "invalid", Reason: "false alarm", Description: "sec low, rewritten", SuggestedComment: "Sec?"}
	body := pageOf(t, h)
	mustContain(t, rowOf(t, body, "f0"), `title="false alarm">Unsure</span>`, `<p class="muted">Unsure: false alarm</p>`, "\nSec?</textarea>")
	_, all := send(h, http.MethodGet, "/pr/a/b/3?view=all", nil)
	mustContain(t, allSection(t, all), `verdict-invalid" title="false alarm">Invalid</span>`)

	h, _, j = pendingSetup(t)
	withGroups(t, j)
	j.Validation = []validatedIssue{{ID: "g0", Verdict: "invalid", Reason: "group no", Description: "G.", SuggestedComment: "G?"}}
	mustContain(t, rowOf(t, pageOf(t, h), "g0"), `title="group no">Unsure</span>`, "\nG?</textarea>")
}

// A security-review issue's revised severity is used only when it is higher; other issues take any revision.
func TestValidatedSecuritySeverity(t *testing.T) {
	for _, tc := range []struct{ orig, revised, want string }{{"High", "Low", "High"}, {"Low", "High", "High"}} {
		h, _, j := pendingSetup(t)
		withValidation(j)
		j.Findings[0].Severity = tc.orig
		j.Validation[5].Severity = tc.revised
		f0 := rowOf(t, pageOf(t, h), "f0")
		mustContain(t, f0, `<span class="badge sev-`+strings.ToLower(tc.want)+`">`+tc.want+`</span>`, "\nsec low</textarea>")
		rf := riskFindings(j.jobStatus)
		if i := slices.IndexFunc(rf, func(f taggedFinding) bool { return f.File == "z.go" }); i < 0 || rf[i].Severity != tc.want {
			t.Errorf("%s → %s: risk counts %v, want %s", tc.orig, tc.revised, rf, tc.want)
		}
	}
	h, _, j := pendingSetup(t)
	withValidation(j)
	mustContain(t, rowOf(t, pageOf(t, h), "f3"), `<span class="badge sev-low">Low</span>`) // code review: downgraded
}
