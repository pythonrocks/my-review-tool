package main

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The buffer is package-level, so these tests do not run in parallel and each starts with debugClear.

func TestDebugBufferCapOrderAndCut(t *testing.T) {
	debugClear()
	t.Cleanup(debugClear)
	for i := range debugCap + 1 {
		debugAdd("app", fmt.Sprint("line ", i))
	}
	got := debugLines()
	if len(got) != debugCap || got[0].Text != fmt.Sprint("line ", debugCap) || got[debugCap-1].Text != "line 1" {
		t.Fatalf("%d lines, newest %q, oldest %q", len(got), got[0].Text, got[len(got)-1].Text)
	}
	debugClear()
	debugAdd("ui", strings.Repeat("é", debugMaxRunes+5)+"\x1b[31m")
	if got := debugLines(); len(got) != 1 || got[0].Source != "ui" || got[0].Text != strings.Repeat("é", debugMaxRunes) {
		t.Errorf("long line stored as %d runes", len([]rune(got[0].Text)))
	}
	debugClear()
	debugAdd("app", "a\tb\x00c\x7fd")
	if got := debugLines()[0].Text; got != "abcd" {
		t.Errorf("control characters kept: %q", got)
	}
}

func TestDebugTeeSplitsLines(t *testing.T) {
	debugClear()
	t.Cleanup(debugClear)
	var file bytes.Buffer
	tee := &debugTee{w: &file}
	for _, s := range []string{"first ", "line\nsecond\n", "third", " part\n", "unfinished"} {
		if n, err := tee.Write([]byte(s)); n != len(s) || err != nil {
			t.Fatalf("Write = %d, %v", n, err)
		}
	}
	if file.String() != "first line\nsecond\nthird part\nunfinished" {
		t.Errorf("file got %q", file.String())
	}
	var texts []string
	for _, e := range debugLines() {
		if e.Source != "app" {
			t.Errorf("source %q", e.Source)
		}
		texts = append(texts, e.Text)
	}
	if strings.Join(texts, "|") != "third part|second|first line" {
		t.Errorf("buffer = %q", texts)
	}
}

func TestDebugRedaction(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"push failed: ghp_" + strings.Repeat("a", 36), "push failed: [redacted]"},
		{"gho_" + strings.Repeat("B", 20) + " and ghs_" + strings.Repeat("1", 30), "[redacted] and [redacted]"},
		{"pat github_pat_" + strings.Repeat("A1_", 10), "pat [redacted]"},
		{"request had Authorization: Bearer abc.def", "request had [redacted]"},
		{"AUTHORIZATION=basic xyz", "[redacted]"},
		{"sent bearer " + strings.Repeat("x", 16) + " ok", "sent [redacted] ok"},
		{"key sk-" + strings.Repeat("z", 24), "key [redacted]"},
		{"GH_TOKEN=abc123 next", "GH_TOKEN=[redacted] next"},
		{"db password: hunter2", "db password: [redacted]"},
		{"client_secret=s3cr3t", "client_secret=[redacted]"},
		{"OPENAI_API_KEY = foo", "OPENAI_API_KEY = [redacted]"},
		{"token expired", "token expired"},
		{"fetch a/b: HTTP 502", "fetch a/b: HTTP 502"},
		{"ghp_short", "ghp_short"},
	} {
		debugClear()
		debugAdd("app", tc.in)
		if got := debugLines()[0].Text; got != tc.want {
			t.Errorf("%q stored as %q, want %q", tc.in, got, tc.want)
		}
	}
	debugClear()
}

// debugReq serves r with show_debug set to on.
func debugReq(t *testing.T, on bool, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	return settingsReq(t, newConfigHolder(config{ShowDebug: on}, "myreview.json"), r)
}

func TestDebugRoutesOff(t *testing.T) {
	debugClear()
	t.Cleanup(debugClear)
	debugAdd("app", "kept")
	for _, r := range []*http.Request{localReq(http.MethodGet, "/debug", ""), localReq(http.MethodPost, "/debug/clear", ""),
		localReq(http.MethodPost, "/debug/js", `{"message":"x"}`)} {
		if rec := debugReq(t, false, r); rec.Code != http.StatusNotFound {
			t.Errorf("%s %s = %d, want 404", r.Method, r.URL, rec.Code)
		}
	}
	if got := debugLines(); len(got) != 1 {
		t.Errorf("buffer changed while off: %v", got)
	}
	if body := get(t, config{Concurrency: 2}, "myreview.json", "/").Body.String(); strings.Contains(body, `href="/debug"`) {
		t.Error("dashboard links to /debug while off")
	}
	if rec := debugReq(t, false, localReq(http.MethodGet, "/static/debug.js", "")); rec.Code != http.StatusOK ||
		rec.Header().Get("Content-Type") != "text/javascript; charset=utf-8" || !bytes.Equal(rec.Body.Bytes(), debugJS) {
		t.Errorf("GET /static/debug.js = %d %q", rec.Code, rec.Header().Get("Content-Type"))
	}
}

func TestDebugPage(t *testing.T) {
	debugClear()
	t.Cleanup(debugClear)
	tee := &debugTee{w: &bytes.Buffer{}}
	tee.Write([]byte("older <b>line</b>\nnewer with ghp_" + strings.Repeat("x", 30) + "\n"))
	if body := get(t, config{Concurrency: 2, ShowDebug: true}, "myreview.json", "/").Body.String(); !strings.Contains(body,
		`<a class="settings-link" href="/debug">Debug</a><a class="settings-link" href="/stats">Statistics</a><a class="settings-link" href="/settings">Settings</a>`) {
		t.Error("dashboard has no Debug link while on")
	}
	rec := debugReq(t, true, localReq(http.MethodGet, "/debug", ""))
	body := rec.Body.String()
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Security-Policy") != csp {
		t.Fatalf("GET /debug = %d", rec.Code)
	}
	mustContain(t, body, "<title>Debug — myReview</title>", `<a class="back-link" href="/">`, `hx-post="/debug/clear"`,
		`<script src="/static/debug.js" defer></script>`, "<td>app</td>", "older &lt;b&gt;line&lt;/b&gt;", "newer with [redacted]")
	if strings.Index(body, "newer with") > strings.Index(body, "older") {
		t.Error("lines not newest first")
	}
	if strings.Contains(body, "ghp_") || strings.Contains(body, "<b>line") {
		t.Error("token or unescaped text on the page")
	}
}

func TestDebugJSAndClear(t *testing.T) {
	debugClear()
	t.Cleanup(debugClear)
	r := localReq(http.MethodPost, "/debug/js", `{"message":"x is undefined","page":"/pr/a/b/3","where":"/static/details.js:12"}`)
	r.Header.Set("Content-Type", "application/json")
	if rec := debugReq(t, true, r); rec.Code != http.StatusNoContent {
		t.Fatalf("POST /debug/js = %d %s", rec.Code, rec.Body)
	}
	long := strings.Repeat("m", debugMaxField+10)
	debugReq(t, true, localReq(http.MethodPost, "/debug/js", `{"message":"`+long+`"}`))
	got := debugLines()
	if len(got) != 2 || got[1].Source != "ui" || got[1].Text != "/pr/a/b/3: x is undefined (/static/details.js:12)" ||
		!strings.Contains(got[0].Text, strings.Repeat("m", debugMaxField)+" (") {
		t.Fatalf("buffer = %+v", got)
	}
	for _, body := range []string{"", "{}", `{"message":"` + strings.Repeat("a", debugMaxBody) + `"}`} {
		if rec := debugReq(t, true, localReq(http.MethodPost, "/debug/js", body)); rec.Code != http.StatusBadRequest {
			t.Errorf("body of %d bytes = %d, want 400", len(body), rec.Code)
		}
	}
	foreign := localReq(http.MethodPost, "/debug/js", `{"message":"x"}`)
	foreign.Header.Set("Origin", "https://evil.example")
	if rec := debugReq(t, true, foreign); rec.Code != http.StatusForbidden {
		t.Errorf("foreign origin = %d, want 403", rec.Code)
	}
	clear := localReq(http.MethodPost, "/debug/clear", "")
	clear.Header.Set("HX-Request", "true")
	if rec := debugReq(t, true, clear); rec.Header().Get("HX-Redirect") != "/debug" {
		t.Errorf("clear: HX-Redirect %q", rec.Header().Get("HX-Redirect"))
	}
	if rec := debugReq(t, true, localReq(http.MethodPost, "/debug/clear", "")); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/debug" {
		t.Errorf("clear without htmx = %d %q", rec.Code, rec.Header().Get("Location"))
	}
	if len(debugLines()) != 0 {
		t.Error("Clear left lines")
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk full") }

func TestDebugTeeIgnoresFileError(t *testing.T) {
	debugClear()
	t.Cleanup(debugClear)
	tee := &debugTee{w: failingWriter{}}
	if n, err := tee.Write([]byte("kept\n")); n != 5 || err != nil {
		t.Fatalf("Write = %d, %v; want 5, nil", n, err)
	}
	if l := debugLines(); len(l) != 1 || l[0].Text != "kept" {
		t.Errorf("buffer = %v", l)
	}
}
