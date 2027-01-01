package main

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"
)

// settingsReq serves r with a handler over h.
func settingsReq(t *testing.T, h *configHolder, r *http.Request) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	q := newReviewQueue(0, workflow{}, resultStore{dir: t.TempDir()})
	newHandler(h, newPoller(nil, nil, noLogin), q, nil, notApproved, noFiles, noContent, noThreads, noResolve).ServeHTTP(rec, r)
	return rec
}

func TestSettingsPageShowsHandEditedConfig(t *testing.T) {
	path := writeConfig(t, handEdited)
	os.MkdirAll(filepath.Join(filepath.Dir(path), "mine"), 0700)
	os.WriteFile(filepath.Join(filepath.Dir(path), "mine", "cr.md"), []byte("my <review> prompt\n"), 0600)
	h, _ := holderFor(t, path)
	rec := settingsReq(t, h, localReq(http.MethodGet, "/settings", ""))
	if rec.Code != http.StatusOK || rec.Header().Get("Content-Security-Policy") != csp {
		t.Fatalf("status %d, CSP %q", rec.Code, rec.Header().Get("Content-Security-Policy"))
	}
	body := rec.Body.String()
	mustContain(t, body,
		"<title>Settings — myReview</title>", `<a class="back-link" href="/">`,
		`<input type="hidden" name="repo" value="a/b">`, `<input type="hidden" name="repo" value="c/d">`,
		"Code review uses codex, Security review uses claude, Architectural review uses claude, Risk assessment uses claude",
		"my &lt;review&gt; prompt", html.EscapeString(securityReviewPrompt)[:200], `name="prompt_risk_assessment"`,
		`name="prompt_reconciliation"`, `hx-get="/settings/prompt-default?step=reconciliation"`, html.EscapeString(reconciliationPrompt)[:200],
		`name="prompt_validation"`, `hx-get="/settings/prompt-default?step=validation"`, html.EscapeString(validationPrompt)[:200], `name="model_validation"`,
		`id="tab-chat"`, `name="prompt_chat"`, `hx-get="/settings/prompt-default?step=chat"`, html.EscapeString(chatPrompt)[:200],
		`hx-get="/settings/status/gh" hx-trigger="load"`, `<h2 id="repos-h" tabindex="-1">`, `hx-get="/settings/status/codex" hx-trigger="load"`,
		`hx-get="/settings/prompt-default?step=code_review"`, `<button id="save">Save</button>`, "need a restart")
	// Mixed agents: each model field's placeholder and suggestions follow its own step's agent.
	mustContain(t, body, `<datalist id="claude-models"><option value="opus"><option value="sonnet"><option value="fable"><option value="haiku"></datalist>`,
		`<label class="label" for="model-code_review">Code review</label>`,
		`id="model-code_review" name="model_code_review" value="gpt-5" placeholder="Codex default" autocomplete="off" spellcheck="false" aria-describedby="model-code_review-error models-hint">`,
		`id="model-security_review" name="model_security_review" value="sonnet" placeholder="opus" list="claude-models" autocomplete`,
		`id="model-risk_assessment" name="model_risk_assessment" value="" placeholder="opus" list="claude-models" autocomplete`,
		`<label class="label" for="model-reconciliation">Reconciliation</label>`,
		`id="model-reconciliation" name="model_reconciliation" value="" placeholder="opus" list="claude-models" autocomplete`,
		`<p id="model-code_review-error" class="field-error"></p>`,
		`<label class="label" for="skills-dir">Skills folder</label>`, `id="skills-dir" name="skills_dir" value="."`, `<p id="skills-dir-error" class="field-error"></p>`)
	if strings.Contains(body, `aria-invalid`) {
		t.Error("a field is marked invalid without an error")
	}
	if strings.Contains(body, `model-chat`) || strings.Contains(body, "Chat uses") {
		t.Error("chat has a model field or is part of the agent choice")
	}
	mustContain(t, body, `<input type="checkbox" name="show_debug" value="1" aria-describedby="debug-hint" checked>`)
	if strings.Contains(body, `type="radio" name="agent" value="claude" checked`) || strings.Contains(body, `type="radio" name="agent" value="codex" checked`) {
		t.Error("an agent is preselected although the steps are mixed")
	}
	if strings.Contains(body, `name="first"`) {
		t.Error("not a first launch")
	}
}

func TestSettingsPageCodexOnlyWithoutReconciliation(t *testing.T) {
	path := writeConfig(t, `{"steps": {"code_review": {"agent": "codex"}, "security_review": {"agent": "codex"}, "risk_assessment": {"agent": "codex"}}}`)
	h, _ := holderFor(t, path)
	if a := h.get().Steps.Reconciliation.Agent; a != "codex" {
		t.Fatalf("reconciliation agent = %q, want codex", a)
	}
	body := settingsReq(t, h, localReq(http.MethodGet, "/settings", "")).Body.String()
	mustContain(t, body, `value="codex" checked`)
	if strings.Contains(body, `value="claude" checked`) || strings.Contains(body, "The steps use different agents") {
		t.Error("the agent radio shows Mixed for a codex-only config")
	}
}

func TestSettingsPageFirstLaunch(t *testing.T) {
	cfg, err := parseConfig("myreview.json", exampleConfig, nil)
	if err != nil {
		t.Fatal(err)
	}
	h := newConfigHolder(cfg, filepath.Join(t.TempDir(), "myreview.json"))
	body := settingsReq(t, h, localReq(http.MethodGet, "/settings?first=1", "")).Body.String()
	mustContain(t, body, "Welcome to myReview", `<button id="save">Save and start</button>`, `<input type="hidden" name="first" value="1">`,
		`value="claude" checked`, `hx-get="/settings/status/codex?first=1" hx-trigger="load"`)
	for _, bad := range []string{"back-link", "different agents", `name="repo"`} {
		if strings.Contains(body, bad) {
			t.Errorf("first launch page has %q", bad)
		}
	}
}

// TestSettingsTemplateHasNoInlineCode backs the CSP: no inline script, style or event handler.
func TestSettingsTemplateHasNoInlineCode(t *testing.T) {
	for _, tag := range regexp.MustCompile(`<script[^>]*>`).FindAllString(settingsHTML, -1) {
		if !strings.Contains(tag, ` src="/`) {
			t.Errorf("inline script %s", tag)
		}
	}
	if m := regexp.MustCompile(`<style|\sstyle=|\son[a-z]+=|hx-on|javascript:`).FindString(settingsHTML); m != "" {
		t.Errorf("template has %q", m)
	}
}

func TestSettingsStatus(t *testing.T) {
	notFound := fmt.Errorf("exec: %w", exec.ErrNotFound)
	all := map[string]fakeCLIResult{
		"gh --version": {out: ghVersion},
		"gh auth status --active --hostname github.com": {out: ghAuthOK},
		"claude --version":   {out: claudeVer},
		"claude auth status": {out: claudeOut},
		"codex --version":    {out: codexVer},
		"codex login status": {out: codexAuthOK},
	}
	tests := []struct {
		path    string
		results map[string]fakeCLIResult
		want    []string
		oob     bool
	}{
		{"/settings/status/gh", all, []string{"logged in</span> gh version 2.72.0 (2025-04-30) as <strong>octo-cat</strong>"}, false},
		{"/settings/status/claude", all, []string{"not logged in</span> 2.1.329 (Claude Code). Run <code>claude auth login</code> in Terminal."}, false},
		{"/settings/status/codex", all, []string{"logged in</span> codex-cli 0.166.0"}, false},
		{"/settings/status/codex?first=1", all, []string{`<section class="panel" id="agent" aria-labelledby="agent-h" hx-swap-oob="true">`, `value="codex" checked`}, true},
		{"/settings/status/codex", map[string]fakeCLIResult{"codex --version": {err: notFound}}, []string{"not found</span> Install it, then run <code>codex login</code>"}, false},
		{"/settings/status/gh", map[string]fakeCLIResult{"gh --version": {out: ghVersion}, "gh auth status --active --hostname github.com": {code: 1}},
			[]string{"not logged in</span>", "<code>gh auth login</code>"}, false},
		{"/settings/status/gh", map[string]fakeCLIResult{"gh --version": {out: "boom", code: 3}}, []string{"could not check (exit 3)"}, false},
	}
	for _, tc := range tests {
		t.Run(tc.path, func(t *testing.T) {
			old := runCLI
			defer func() { runCLI = old }()
			runCLI = fakeCLI(t, tc.results)
			h := newConfigHolder(defaultConfig(), "myreview.json")
			rec := settingsReq(t, h, localReq(http.MethodGet, tc.path, ""))
			body := rec.Body.String()
			mustContain(t, body, tc.want...)
			if got := strings.Contains(body, "hx-swap-oob"); got != tc.oob {
				t.Errorf("oob agent = %v, want %v", got, tc.oob)
			}
			for _, bad := range []string{"gho_", "Token", "@", "Secret"} {
				if strings.Contains(body, bad) {
					t.Errorf("body shows %q: %s", bad, body)
				}
			}
		})
	}
	t.Run("codex first with claude logged in: no oob", func(t *testing.T) {
		old := runCLI
		defer func() { runCLI = old }()
		res := map[string]fakeCLIResult{}
		for k, v := range all {
			res[k] = v
		}
		res["claude auth status"] = fakeCLIResult{out: claudeOK}
		runCLI = fakeCLI(t, res)
		body := settingsReq(t, newConfigHolder(defaultConfig(), "myreview.json"), localReq(http.MethodGet, "/settings/status/codex?first=1", "")).Body.String()
		if strings.Contains(body, "hx-swap-oob") {
			t.Error("agent swapped although Claude is logged in")
		}
	})
	t.Run("codex first, slow codex: claude gets its own timeout", func(t *testing.T) {
		old, oldT := runCLI, cliCheckTimeout
		defer func() { runCLI, cliCheckTimeout = old, oldT }()
		cliCheckTimeout = 300 * time.Millisecond
		res := map[string]fakeCLIResult{}
		for k, v := range all {
			res[k] = v
		}
		res["claude auth status"] = fakeCLIResult{out: claudeOK}
		fake := fakeCLI(t, res)
		runCLI = func(ctx context.Context, name string, args ...string) ([]byte, int, error) {
			if name == "codex" && args[0] == "login" {
				time.Sleep(250 * time.Millisecond) // leaves 50 ms of codex's timeout, less than claude needs
			} else if name == "claude" {
				time.Sleep(60 * time.Millisecond)
			}
			if ctx.Err() != nil {
				return nil, -1, ctx.Err()
			}
			return fake(ctx, name, args...)
		}
		body := settingsReq(t, newConfigHolder(defaultConfig(), "myreview.json"), localReq(http.MethodGet, "/settings/status/codex?first=1", "")).Body.String()
		mustContain(t, body, "logged in</span> codex-cli")
		if strings.Contains(body, "hx-swap-oob") {
			t.Error("Codex preselected although Claude is logged in")
		}
	})
	t.Run("timeout", func(t *testing.T) {
		old, oldT := runCLI, cliCheckTimeout
		defer func() { runCLI, cliCheckTimeout = old, oldT }()
		cliCheckTimeout = 20 * time.Millisecond
		runCLI = func(ctx context.Context, name string, args ...string) ([]byte, int, error) {
			<-ctx.Done()
			return []byte(secretToken), -1, ctx.Err()
		}
		body := settingsReq(t, newConfigHolder(defaultConfig(), "myreview.json"), localReq(http.MethodGet, "/settings/status/gh", "")).Body.String()
		mustContain(t, body, "check timed out")
		if strings.Contains(body, "gho_") {
			t.Error("raw output shown")
		}
	})
	t.Run("unknown cli", func(t *testing.T) {
		if rec := settingsReq(t, newConfigHolder(defaultConfig(), "myreview.json"), localReq(http.MethodGet, "/settings/status/sh", "")); rec.Code != http.StatusNotFound {
			t.Errorf("status %d, want 404", rec.Code)
		}
	})
}

func TestSettingsPromptDefault(t *testing.T) {
	h := newConfigHolder(defaultConfig(), "myreview.json")
	for step, prompt := range map[string]string{"risk_assessment": riskPrompt, "reconciliation": reconciliationPrompt, "validation": validationPrompt,
		"architectural_review": architecturalReviewPrompt} {
		rec := settingsReq(t, h, localReq(http.MethodGet, "/settings/prompt-default?step="+step, ""))
		want := `<textarea id="prompt-` + step + `" name="prompt_` + step + `" rows="16" spellcheck="false">` + "\n" + html.EscapeString(prompt) + "</textarea>"
		if rec.Code != http.StatusOK || rec.Body.String() != want {
			t.Errorf("%s: status %d, body %q", step, rec.Code, rec.Body)
		}
	}
	for _, step := range []string{"", "nope", "code-review"} {
		if rec := settingsReq(t, h, localReq(http.MethodGet, "/settings/prompt-default?step="+step, "")); rec.Code != http.StatusBadRequest {
			t.Errorf("step %q: status %d, want 400", step, rec.Code)
		}
	}
}

// settingsForm is a POST /settings body for cfg's current values, with the repos and agent given.
func settingsForm(cfg config, agent string, repos ...string) url.Values {
	v := url.Values{"agent": {agent}, "repo": repos,
		"prompt_code_review": {cfg.Steps.CodeReview.Prompt}, "prompt_security_review": {cfg.Steps.SecurityReview.Prompt},
		"prompt_risk_assessment": {cfg.Steps.RiskAssessment.Prompt}, "skills_dir": {cfg.skillsDirRaw},
		"model_code_review": {cfg.Steps.CodeReview.Model}, "model_security_review": {cfg.Steps.SecurityReview.Model},
		"model_risk_assessment": {cfg.Steps.RiskAssessment.Model},
		"prompt_reconciliation": {cfg.Steps.Reconciliation.Prompt}, "model_reconciliation": {cfg.Steps.Reconciliation.Model},
		"prompt_validation": {cfg.Steps.Validation.Prompt}, "model_validation": {cfg.Steps.Validation.Model},
		"prompt_architectural_review": {cfg.Steps.ArchitecturalReview.Prompt}, "model_architectural_review": {cfg.Steps.ArchitecturalReview.Model},
		"prompt_chat": {cfg.Steps.Chat.Prompt}}
	if cfg.ShowDebug {
		v.Set("show_debug", "1")
	}
	if cfg.AutoReview {
		v.Set("auto_review", "1")
	}
	if cfg.ValidateIssues {
		v.Set("validate_issues", "1")
	}
	if cfg.ShowOwnPRs {
		v.Set("show_own_prs", "1")
	}
	if cfg.CollectCommentStats {
		v.Set("collect_comment_stats", "1")
	}
	return v
}

func postSettings(t *testing.T, h *configHolder, v url.Values, htmx bool, origin string) *httptest.ResponseRecorder {
	t.Helper()
	r := localReq(http.MethodPost, "/settings", v.Encode())
	if htmx {
		r.Header.Set("HX-Request", "true")
	}
	if origin != "" {
		r.Header.Set("Origin", origin)
	}
	return settingsReq(t, h, r)
}

func TestSettingsSaveFirstLaunch(t *testing.T) {
	path := filepath.Join(t.TempDir(), "myreview.json")
	cfg, _ := parseConfig(path, exampleConfig, nil)
	h := newConfigHolder(cfg, path)
	f := &fakeRepoView{}
	h.repoView = f.view
	var applied []string
	h.onApply = func(c config) { applied = c.Repositories }
	v := settingsForm(cfg, "codex", "a/b")
	v.Set("first", "1")
	rec := postSettings(t, h, v, true, appOrigin)
	if rec.Code != http.StatusOK || rec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("status %d, HX-Redirect %q: %s", rec.Code, rec.Header().Get("HX-Redirect"), rec.Body)
	}
	if m := mode(t, path); m != 0600 {
		t.Errorf("config mode %v, want 0600", m)
	}
	got, err := loadConfig(path)
	if err != nil || len(got.Repositories) != 1 || got.Steps.CodeReview.Agent != "codex" || got.Steps.SecurityReview.Agent != "codex" || got.Steps.RiskAssessment.Agent != "codex" || got.Steps.Reconciliation.Agent != "codex" ||
		got.Steps.ArchitecturalReview.Agent != "codex" || got.Steps.Validation.Agent != "codex" {
		t.Errorf("saved %+v, %v", got, err)
	}
	if saved := readFile(t, path); !strings.Contains(saved, `"skills_dir": ""`) || strings.Count(saved, `"model": ""`) != 6 {
		t.Errorf("empty skills folder or models not written: %s", saved)
	}
	if len(applied) != 1 || h.get().Repositories[0] != "a/b" {
		t.Errorf("not applied live: %v, %v", applied, h.get().Repositories)
	}
	// Without htmx (JS off) the browser gets a 303.
	if rec := postSettings(t, h, settingsForm(h.get(), "", "a/b"), false, ""); rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/" {
		t.Errorf("plain POST: status %d, Location %q", rec.Code, rec.Header().Get("Location"))
	}
}

func TestSettingsSaveKeepsMixedAgents(t *testing.T) {
	path := writeConfig(t, handEdited)
	os.MkdirAll(filepath.Join(filepath.Dir(path), "mine"), 0700)
	os.WriteFile(filepath.Join(filepath.Dir(path), "mine", "cr.md"), []byte("mine\n"), 0600)
	h, _ := holderFor(t, path)
	if rec := postSettings(t, h, settingsForm(h.get(), "", "a/b", "c/d"), true, ""); rec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	s := h.get().Steps
	if s.CodeReview.Agent != "codex" || s.SecurityReview.Agent != "claude" || s.CodeReview.PromptFile != "mine/cr.md" {
		t.Errorf("per-step agents or prompt file not kept: %+v", s)
	}
	if rec := postSettings(t, h, settingsForm(h.get(), "claude", "a/b", "c/d"), true, ""); rec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if s := h.get().Steps; s.CodeReview.Agent != "claude" || s.SecurityReview.Agent != "claude" || s.RiskAssessment.Agent != "claude" {
		t.Errorf("choosing claude did not set every step: %+v", s)
	}
}

func TestSettingsSaveRefused(t *testing.T) {
	path := writeConfig(t, `{"repositories": ["a/b"]}`)
	h, _ := holderFor(t, path)
	before := readFile(t, path)
	big := strings.Repeat("x", maxPromptBytes+1)
	tests := []struct {
		name string
		edit func(v url.Values)
		want string
	}{
		{"blank prompt", func(v url.Values) { v.Set("prompt_code_review", " \n") }, "code_review prompt is blank"},
		{"big prompt", func(v url.Values) { v.Set("prompt_security_review", big) }, "security_review prompt is 65537 bytes, at most 65536"},
		{"NUL", func(v url.Values) { v.Set("prompt_risk_assessment", "a\x00b") }, "risk_assessment prompt contains a NUL byte"},
		{"bad repo", func(v url.Values) { v.Add("repo", "-R/x") }, "repository &#34;-R/x&#34;: not owner/name"},
		{"bad agent", func(v url.Values) { v.Set("agent", "gpt") }, "agent must be"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			v := settingsForm(h.get(), "", "a/b")
			v.Set("prompt_code_review", "my edited prompt")
			tc.edit(v)
			for _, htmx := range []bool{true, false} {
				rec := postSettings(t, h, v, htmx, "")
				if rec.Code != http.StatusUnprocessableEntity {
					t.Fatalf("htmx %v: status %d, want 422", htmx, rec.Code)
				}
				body := rec.Body.String()
				mustContain(t, body, `<p class="alert alert-error" role="alert"><span>`, tc.want, `<input type="hidden" name="repo" value="a/b">`)
				if tc.name != "blank prompt" {
					mustContain(t, body, "my edited prompt")
				}
				if htmx == strings.Contains(body, "<!DOCTYPE html>") {
					t.Errorf("htmx %v: whole page = %v", htmx, !htmx)
				}
			}
			if readFile(t, path) != before {
				t.Error("config changed")
			}
		})
	}
	t.Run("selected tab kept", func(t *testing.T) {
		for tab, want := range map[string]string{"risk_assessment": "risk_assessment", "": "code_review", "evil\"x": "code_review"} {
			v := settingsForm(h.get(), "", "a/b")
			v.Set("prompt_code_review", "")
			v.Set("tab", tab)
			body := postSettings(t, h, v, true, "").Body.String()
			mustContain(t, body, `<input type="hidden" name="tab" value="`+want+`">`, `id="tab-`+want+`" aria-controls="panel-`+want+`" aria-selected="true">`)
			if strings.Count(body, `aria-selected="true"`) != 1 {
				t.Errorf("tab %q: not exactly one selected tab", tab)
			}
		}
	})
}

func TestSettingsSaveForeignOrigin(t *testing.T) {
	path := writeConfig(t, `{"repositories": ["a/b"]}`)
	h, _ := holderFor(t, path)
	before := readFile(t, path)
	rec := postSettings(t, h, settingsForm(h.get(), "codex", "a/b"), true, "https://evil.example")
	if rec.Code != http.StatusForbidden || rec.Header().Get("Content-Security-Policy") != csp {
		t.Errorf("status %d, CSP %q", rec.Code, rec.Header().Get("Content-Security-Policy"))
	}
	if readFile(t, path) != before {
		t.Error("config changed")
	}
}

func TestSettingsPageShowsSkillsDirAndModelsEscaped(t *testing.T) {
	path := writeConfig(t, `{"skills_dir": "s&k", "steps": {"code_review": {"agent": "codex", "model": "<m>"}, "security_review": {"agent": "codex"}, "risk_assessment": {"agent": "codex"}, "reconciliation": {"agent": "codex"}}}`)
	os.Mkdir(filepath.Join(filepath.Dir(path), "s&k"), 0700)
	h, _ := holderFor(t, path)
	body := settingsReq(t, h, localReq(http.MethodGet, "/settings", "")).Body.String()
	mustContain(t, body, `name="skills_dir" value="s&amp;k"`, `name="model_code_review" value="&lt;m&gt;" placeholder="Codex default" autocomplete`,
		`name="model_security_review" value="" placeholder="Codex default" autocomplete`)
	if strings.Contains(body, `list="claude-models"`) {
		t.Error("Claude suggestions on a Codex step")
	}
}

// The architectural review prompt and model are shown, saved, and used by the next workflow.
func TestSettingsSaveArchitecturalReview(t *testing.T) {
	path := writeConfig(t, `{"repositories": ["a/b"]}`)
	dir := filepath.Dir(path)
	h, _ := holderFor(t, path)
	var applied config
	h.onApply = func(c config) { applied = c }
	mustContain(t, settingsReq(t, h, localReq(http.MethodGet, "/settings", "")).Body.String(),
		`>Code review</button><button type="button" role="tab" id="tab-security_review"`,
		`>Security review</button><button type="button" role="tab" id="tab-architectural_review"`,
		`hx-get="/settings/prompt-default?step=architectural_review"`, `name="prompt_architectural_review"`,
		html.EscapeString(architecturalReviewPrompt)[:200], `<label class="label" for="model-architectural_review">Architectural review</label>`,
		`name="model_architectural_review" value=""`)
	v := settingsForm(h.get(), "", "a/b")
	v.Set("prompt_architectural_review", "MY ARCH PROMPT")
	v.Set("model_architectural_review", "sonnet")
	if rec := postSettings(t, h, v, true, ""); rec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if got := readFile(t, filepath.Join(dir, "prompts", "architectural-review.md")); got != "MY ARCH PROMPT" {
		t.Errorf("prompt file = %q", got)
	}
	var saved struct{ Steps map[string]map[string]string }
	json.Unmarshal([]byte(readFile(t, path)), &saved)
	if s := saved.Steps["architectural_review"]; s["prompt_file"] != "prompts/architectural-review.md" || s["model"] != "sonnet" {
		t.Errorf("saved step = %v", s)
	}
	var input, model string
	run := func(_ context.Context, _, in, _, _, _ string, _ []string, _, m string, _ bool) (stepResult, error) {
		input, model = in, m
		return stepResult{}, nil
	}
	w := newWorkflow(applied, fixedPolicy(t, "", nil), run)
	pol, _ := w.policy(context.Background(), "a/b")
	if _, err := w.architecturalReview(context.Background(), pr(1), workspace{Policy: pol}); err != nil || !strings.HasPrefix(input, "MY ARCH PROMPT\n\n") || model != "sonnet" {
		t.Errorf("next workflow: %v, model %q, input %q", err, model, input)
	}
}

func TestSettingsSaveSkillsDirAndModels(t *testing.T) {
	path := writeConfig(t, `{"repositories": ["a/b"]}`)
	dir := filepath.Dir(path)
	os.Mkdir(filepath.Join(dir, "skills"), 0700)
	h, _ := holderFor(t, path)
	var applied config
	h.onApply = func(c config) { applied = c }
	v := settingsForm(h.get(), "", "a/b")
	v.Set("skills_dir", "skills")
	v.Set("model_security_review", "sonnet")
	if rec := postSettings(t, h, v, true, ""); rec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	if applied.SkillsDir != filepath.Join(dir, "skills") || applied.Steps.SecurityReview.Model != "sonnet" {
		t.Errorf("applied SkillsDir %q, models %+v", applied.SkillsDir, applied.Steps)
	}
	// The page shows the folder as written, not the resolved path.
	mustContain(t, settingsReq(t, h, localReq(http.MethodGet, "/settings", "")).Body.String(), `name="skills_dir" value="skills"`, `name="model_security_review" value="sonnet"`)
}

func TestSettingsSaveFieldErrors(t *testing.T) {
	path := writeConfig(t, `{"repositories": ["a/b"]}`)
	dir := filepath.Dir(path)
	os.WriteFile(filepath.Join(dir, "afile"), nil, 0600)
	h, _ := holderFor(t, path)
	before := readFile(t, path)
	tests := []struct{ field, value, id, want string }{
		{"skills_dir", "nope", "skills-dir", "skills_dir: stat " + filepath.Join(dir, "nope") + ": no such file or directory"},
		{"skills_dir", "afile", "skills-dir", "skills_dir: " + filepath.Join(dir, "afile") + " is not a directory"},
		{"model_code_review", "-x", "model-code_review", `code_review model must not start with &#34;-&#34; or contain whitespace or control characters, got &#34;-x&#34;`},
		{"model_security_review", "a b", "model-security_review", `security_review model must not start with &#34;-&#34; or contain whitespace or control characters, got &#34;a b&#34;`},
	}
	for _, tc := range tests {
		t.Run(tc.field+"="+tc.value, func(t *testing.T) {
			v := settingsForm(h.get(), "", "a/b")
			v.Set("model_risk_assessment", "haiku")
			v.Set(tc.field, tc.value)
			rec := postSettings(t, h, v, true, "")
			if rec.Code != http.StatusUnprocessableEntity {
				t.Fatalf("status %d, want 422", rec.Code)
			}
			body := rec.Body.String()
			mustContain(t, body, `<p class="alert alert-error" role="alert"><span>`+tc.want+`</span></p>`,
				`<p id="`+tc.id+`-error" class="field-error">`+tc.want+`</p>`,
				`name="`+tc.field+`" value="`+html.EscapeString(tc.value)+`"`, `aria-describedby="`+tc.id+`-error`,
				`name="model_risk_assessment" value="haiku"`)
			if strings.Count(body, `aria-invalid="true"`) != 1 || !regexp.MustCompile(`id="`+tc.id+`" [^>]*aria-invalid="true">`).MatchString(body) {
				t.Errorf("aria-invalid not only on %s", tc.id)
			}
			if readFile(t, path) != before {
				t.Error("config changed")
			}
		})
	}
}

func TestSettingsSaveCommentStats(t *testing.T) {
	path := writeConfig(t, `{"repositories": ["a/b"], "my_note": "keep"}`)
	h, _ := holderFor(t, path)
	box := `<input type="checkbox" name="collect_comment_stats" value="1" aria-describedby="stats-hint"`
	if body := settingsReq(t, h, localReq(http.MethodGet, "/settings", "")).Body.String(); !strings.Contains(body, box+`><span>Collect comment statistics</span>`) {
		t.Error("Collect comment statistics checkbox missing or checked")
	}
	v := settingsForm(h.get(), "", "a/b")
	v.Set("collect_comment_stats", "1")
	if rec := postSettings(t, h, v, true, appOrigin); rec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("Save: %d %s", rec.Code, rec.Body)
	}
	if saved := readFile(t, path); !h.get().CollectCommentStats || !strings.Contains(saved, `"collect_comment_stats": true`) || !strings.Contains(saved, `"my_note": "keep"`) {
		t.Errorf("saved %s", saved)
	}
	if body := settingsReq(t, h, localReq(http.MethodGet, "/settings", "")).Body.String(); !strings.Contains(body, box+` checked>`) {
		t.Error("checkbox not checked after Save")
	}
	v.Del("collect_comment_stats")
	postSettings(t, h, v, true, appOrigin)
	if h.get().CollectCommentStats || !strings.Contains(readFile(t, path), `"collect_comment_stats": false`) {
		t.Error("unchecking did not turn it off")
	}
}

func TestSettingsSaveShowDebug(t *testing.T) {
	path := writeConfig(t, `{"repositories": ["a/b"], "concurrency": 3, "my_note": "keep"}`)
	h, _ := holderFor(t, path)
	if body := settingsReq(t, h, localReq(http.MethodGet, "/settings", "")).Body.String(); !strings.Contains(body,
		`<input type="checkbox" name="show_debug" value="1" aria-describedby="debug-hint"><span>Show debug data</span>`) {
		t.Error("Show debug data checkbox missing or checked")
	}
	if rec := settingsReq(t, h, localReq(http.MethodGet, "/debug", "")); rec.Code != http.StatusNotFound {
		t.Fatalf("GET /debug before Save = %d", rec.Code)
	}
	v := settingsForm(h.get(), "", "a/b")
	v.Set("show_debug", "1")
	if rec := postSettings(t, h, v, true, appOrigin); rec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("Save: %d %s", rec.Code, rec.Body)
	}
	saved := readFile(t, path)
	if !strings.Contains(saved, `"show_debug": true`) || !strings.Contains(saved, `"my_note": "keep"`) || !strings.Contains(saved, `"concurrency": 3`) {
		t.Errorf("saved %s", saved)
	}
	if rec := settingsReq(t, h, localReq(http.MethodGet, "/debug", "")); rec.Code != http.StatusOK {
		t.Errorf("GET /debug after Save = %d, want 200 without a restart", rec.Code)
	}
	v.Del("show_debug") // unchecked: the browser sends no field
	postSettings(t, h, v, true, appOrigin)
	if h.get().ShowDebug || !strings.Contains(readFile(t, path), `"show_debug": false`) {
		t.Error("unchecking did not turn it off")
	}
}

func TestSettingsSaveAutoReview(t *testing.T) {
	path := writeConfig(t, `{"repositories": ["a/b"], "concurrency": 3, "my_note": "keep"}`)
	h, _ := holderFor(t, path)
	if body := settingsReq(t, h, localReq(http.MethodGet, "/settings", "")).Body.String(); !strings.Contains(body,
		`<input type="checkbox" name="auto_review" value="1" aria-describedby="auto-review-hint" checked><span>Run reviews automatically</span>`) {
		t.Error("Run reviews automatically checkbox missing or unchecked")
	}
	v := settingsForm(h.get(), "", "a/b")
	if v.Get("auto_review") != "1" {
		t.Fatal("form does not send the checked box")
	}
	v.Del("auto_review") // unchecked: the browser sends no field
	if rec := postSettings(t, h, v, true, appOrigin); rec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("Save: %d %s", rec.Code, rec.Body)
	}
	saved := readFile(t, path)
	if h.get().AutoReview || !strings.Contains(saved, `"auto_review": false`) || !strings.Contains(saved, `"my_note": "keep"`) || !strings.Contains(saved, `"concurrency": 3`) {
		t.Errorf("auto_review %v, saved %s", h.get().AutoReview, saved)
	}
	if cfg, err := loadConfig(path); err != nil || cfg.AutoReview { // what the app reads after a restart
		t.Errorf("reloaded auto_review = %v, err %v", cfg.AutoReview, err)
	}
}

func TestSettingsSaveValidateIssues(t *testing.T) {
	path := writeConfig(t, `{"repositories": ["a/b"], "my_note": "keep"}`)
	h, _ := holderFor(t, path)
	if body := settingsReq(t, h, localReq(http.MethodGet, "/settings", "")).Body.String(); !strings.Contains(body,
		`<input type="checkbox" name="validate_issues" value="1" aria-describedby="validate-hint" checked><span>Validate issues</span>`) {
		t.Error("Validate issues checkbox missing or unchecked")
	}
	v := settingsForm(h.get(), "", "a/b")
	v.Del("validate_issues")
	v.Set("prompt_validation", "Check.")
	v.Set("model_validation", "sonnet")
	if rec := postSettings(t, h, v, true, appOrigin); rec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("Save: %d %s", rec.Code, rec.Body)
	}
	saved := readFile(t, path)
	cfg, err := loadConfig(path)
	if err != nil || cfg.ValidateIssues || !strings.Contains(saved, `"validate_issues": false`) || !strings.Contains(saved, `"my_note": "keep"`) ||
		cfg.Steps.Validation.Prompt != "Check." || cfg.Steps.Validation.Model != "sonnet" || cfg.Steps.Validation.Agent != "claude" {
		t.Errorf("reloaded %+v, err %v, saved %s", cfg.Steps.Validation, err, saved)
	}
	v.Set("validate_issues", "1")
	postSettings(t, h, v, true, appOrigin)
	if cfg, err := loadConfig(path); err != nil || !cfg.ValidateIssues {
		t.Errorf("checking did not turn it on: %v", err)
	}
}

func TestSettingsSaveShowOwnPRs(t *testing.T) {
	path := writeConfig(t, `{"repositories": ["a/b"], "my_note": "keep"}`)
	h, _ := holderFor(t, path)
	if body := settingsReq(t, h, localReq(http.MethodGet, "/settings", "")).Body.String(); !strings.Contains(body,
		`<input type="checkbox" name="show_own_prs" value="1" aria-describedby="show-own-hint"><span>Show my own pull requests</span>`) {
		t.Error("Show my own pull requests checkbox missing or checked")
	}
	q := newReviewQueue(0, workflow{}, resultStore{dir: t.TempDir()})
	h.onApply = func(c config) { q.setShowOwn(c.ShowOwnPRs) } // as in main.go
	v := settingsForm(h.get(), "", "a/b")
	v.Set("show_own_prs", "1")
	if rec := postSettings(t, h, v, true, appOrigin); rec.Header().Get("HX-Redirect") != "/" {
		t.Fatalf("Save: %d %s", rec.Code, rec.Body)
	}
	if saved := readFile(t, path); !h.get().ShowOwnPRs || !q.showOwn || !strings.Contains(saved, `"show_own_prs": true`) || !strings.Contains(saved, `"my_note": "keep"`) {
		t.Errorf("show_own_prs %v, queue %v, saved %s", h.get().ShowOwnPRs, q.showOwn, saved)
	}
	if cfg, err := loadConfig(path); err != nil || !cfg.ShowOwnPRs {
		t.Errorf("reloaded show_own_prs = %v, err %v", cfg.ShowOwnPRs, err)
	}
	if body := settingsReq(t, h, localReq(http.MethodGet, "/settings", "")).Body.String(); !strings.Contains(body, `name="show_own_prs" value="1" aria-describedby="show-own-hint" checked>`) {
		t.Error("checkbox not checked after Save")
	}
	v.Del("show_own_prs")
	postSettings(t, h, v, true, appOrigin)
	if h.get().ShowOwnPRs || q.showOwn || !strings.Contains(readFile(t, path), `"show_own_prs": false`) {
		t.Error("unchecking did not turn it off")
	}
}
