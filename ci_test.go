package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
)

func TestParsePRsChecks(t *testing.T) {
	run := func(name, workflow, status, conclusion, url string) string {
		return `{"__typename":"CheckRun","name":"` + name + `","workflowName":"` + workflow + `","status":"` + status + `","conclusion":"` + conclusion + `","detailsUrl":"` + url + `"}`
	}
	ctx := func(name, state, url string) string {
		return `{"__typename":"StatusContext","context":"` + name + `","state":"` + state + `","targetUrl":"` + url + `"}`
	}
	for _, c := range []struct {
		name, rollup string // rollup is the raw JSON after "statusCheckRollup":, or "" for no field
		want         []check
	}{
		{"missing rollup", "", nil},
		{"null rollup", "null", nil},
		{"empty rollup", "[]", nil},
		{"check run success", "[" + run("build", "", "COMPLETED", "SUCCESS", "https://x/1") + "]", []check{{"build", "pass", "https://x/1"}}},
		{"check run failure", "[" + run("build", "", "COMPLETED", "FAILURE", "") + "]", []check{{"build", "fail", ""}}},
		{"check run cancelled", "[" + run("build", "", "COMPLETED", "CANCELLED", "") + "]", []check{{"build", "fail", ""}}},
		{"check run in progress", "[" + run("build", "", "IN_PROGRESS", "", "") + "]", []check{{"build", "pending", ""}}},
		{"check run skipped", "[" + run("build", "", "COMPLETED", "SKIPPED", "") + "]", []check{{"build", "neutral", ""}}},
		{"check run unknown conclusion", "[" + run("build", "", "COMPLETED", "", "") + "]", []check{{"build", "pending", ""}}},
		{"workflow prefix", "[" + run("test", "CI", "COMPLETED", "SUCCESS", "") + "]", []check{{"CI / test", "pass", ""}}},
		{"status success", "[" + ctx("ci/jenkins", "SUCCESS", "https://j/1") + "]", []check{{"ci/jenkins", "pass", "https://j/1"}}},
		{"status failure", "[" + ctx("ci/jenkins", "FAILURE", "") + "]", []check{{"ci/jenkins", "fail", ""}}},
		{"status error", "[" + ctx("ci/jenkins", "ERROR", "") + "]", []check{{"ci/jenkins", "fail", ""}}},
		{"status pending", "[" + ctx("ci/jenkins", "PENDING", "") + "]", []check{{"ci/jenkins", "pending", ""}}},
		{"unknown typename skipped, order kept", "[" + ctx("b", "SUCCESS", "") + `,{"__typename":"Other","name":"x"},` + run("a", "", "COMPLETED", "FAILURE", "") + "]",
			[]check{{"b", "pass", ""}, {"a", "fail", ""}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			field := ""
			if c.rollup != "" {
				field = `,"statusCheckRollup":` + c.rollup
			}
			prs, err := parsePRs("o/r", []byte(`[{"number":1,"title":"t","headRefOid":"h"`+field+`}]`))
			if err != nil {
				t.Fatal(err)
			}
			if got := prs[0].Checks; !slices.Equal(got, c.want) {
				t.Errorf("got %v, want %v", got, c.want)
			}
		})
	}
}

func TestCIView(t *testing.T) {
	for _, c := range []struct {
		name   string
		checks []check
		want   ciInd
	}{
		{"passing", []check{{"a", "pass", ""}, {"b", "neutral", ""}}, ciInd{"passing", "✓", "CI passing: 2 checks", "ci-passing"}},
		{"passing one", []check{{"a", "pass", ""}}, ciInd{"passing", "✓", "CI passing: 1 check", "ci-passing"}},
		{"only neutral", []check{{"a", "neutral", ""}}, ciInd{"passing", "✓", "CI passing: 1 check", "ci-passing"}},
		{"failing with pending", []check{{"a", "fail", ""}, {"b", "pending", ""}, {"c", "fail", ""}, {"d", "pass", ""}},
			ciInd{"failing", "✕", "CI failing: a, c; pending: b", "ci-failing"}},
		{"failing", []check{{"a", "fail", ""}}, ciInd{"failing", "✕", "CI failing: a", "ci-failing"}},
		{"pending", []check{{"a", "pending", ""}, {"b", "pass", ""}, {"c", "pending", ""}}, ciInd{"pending", "●", "CI pending: a, c", "ci-pending"}},
		{"none", nil, ciInd{"none", "", "No CI checks", ""}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := ciView(pullRequest{Checks: c.checks}); got != c.want {
				t.Errorf("got %+v, want %+v", got, c.want)
			}
		})
	}
}

func TestCIRendering(t *testing.T) {
	ind := func(label, class, symbol string) string {
		return `<span class="ind" role="img" aria-label="` + label + `" title="` + label + `"><span class="ci ` + class + `">` + symbol + `</span></span>`
	}
	for _, c := range []struct {
		name, cell, line string
		checks           []check
		list             []string // check list items; none means no list
	}{
		{"none", "", "no checks", nil, nil},
		{"passing", ind("CI passing: 2 checks", "ci-passing", "✓"), ind("CI passing: 2 checks", "ci-passing", "✓") + " passing",
			[]check{{"CI / build", "pass", "https://ci.example/1"}, {"lint", "neutral", ""}},
			[]string{`<li>` + ind("CI / build: pass", "ci-pass", "✓") + ` <a href="https://ci.example/1">CI / build</a> pass</li>`,
				`<li>` + ind("lint: neutral", "ci-neutral", "–") + ` lint neutral</li>`}},
		{"failing", ind("CI failing: test; pending: deploy", "ci-failing", "✕"), ind("CI failing: test; pending: deploy", "ci-failing", "✕") + " failing",
			[]check{{"test", "fail", ""}, {"deploy", "pending", ""}},
			[]string{`<li>` + ind("test: fail", "ci-fail", "✕") + ` test fail</li>`, `<li>` + ind("deploy: pending", "ci-pending", "●") + ` deploy pending</li>`}},
		{"pending", ind("CI pending: &lt;b&gt;", "ci-pending", "●"), ind("CI pending: &lt;b&gt;", "ci-pending", "●") + " pending",
			[]check{{"<b>", "pending", ""}},
			[]string{`<li>` + ind("&lt;b&gt;: pending", "ci-pending", "●") + ` &lt;b&gt; pending</li>`}},
	} {
		t.Run(c.name, func(t *testing.T) {
			cfg := config{Repositories: []string{"a/b"}, Concurrency: 2}
			pr := pullRequest{Repo: "a/b", Number: 1, HeadSHA: "h", Checks: c.checks}
			p := newPoller(cfg.Repositories, (&fakeFetch{prs: map[string][]pullRequest{"a/b": {pr}}}).fetch, noLogin)
			p.poll(context.Background())
			q := newReviewQueue(0, workflow{}, resultStore{dir: t.TempDir()})
			rec := httptest.NewRecorder()
			newHandler(newConfigHolder(cfg, "myreview.json"), p, q, nil, nil, noFiles, noContent, noThreads, noResolve).ServeHTTP(rec, localReq(http.MethodGet, "/", ""))
			body := rec.Body.String()
			// Draft is empty; Status (no reviews) follows the CI cell.
			mustContain(t, body, "<th>Draft</th><th>CI</th><th>Status</th>", `<td></td><td>`+c.cell+`</td><td></td><td><span class="badge status-not-queued">`)
			if c.cell == "" && strings.Contains(body, `class="ci `) {
				t.Errorf("dashboard has a ci span for no checks:\n%s", body)
			}

			_, body = details(t, cfg, p, q, "/pr/a/b/1")
			mustContain(t, body, "<li>CI <strong>"+c.line+"</strong></li>")
			mustContain(t, body, c.list...)
			if has := strings.Contains(body, `<ul class="ci-checks">`); has != (c.list != nil) {
				t.Errorf("check list shown = %v, want %v", has, c.list != nil)
			}
		})
	}
}
