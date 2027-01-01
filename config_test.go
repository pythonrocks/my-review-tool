package main

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func writeConfig(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "myreview.json")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestLoadConfigValid(t *testing.T) {
	cfg, err := loadConfig(writeConfig(t, `{"repositories": ["a/b", "c/d"], "concurrency": 3, "extra": 1}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Repositories) != 2 || cfg.Repositories[0] != "a/b" || cfg.Repositories[1] != "c/d" || cfg.Concurrency != 3 {
		t.Errorf("cfg = %+v", cfg)
	}
}

func TestLoadConfigDefaults(t *testing.T) {
	for _, body := range []string{`{}`, `{"repositories": []}`, `{"repositories": null}`} {
		cfg, err := loadConfig(writeConfig(t, body))
		if err != nil {
			t.Errorf("%s: %v", body, err)
		}
		if len(cfg.Repositories) != 0 || cfg.Concurrency != 2 || !cfg.AutoReview {
			t.Errorf("%s: cfg = %+v, want empty list, concurrency 2 and auto_review on", body, cfg)
		}
	}
}

func TestLoadConfigAutoReviewOff(t *testing.T) {
	cfg, err := loadConfig(writeConfig(t, `{"auto_review": false}`))
	if err != nil || cfg.AutoReview {
		t.Errorf("auto_review = %v, err %v", cfg.AutoReview, err)
	}
}

func TestLoadConfigMissingFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nope.json")
	_, err := loadConfig(path)
	if err == nil || !strings.HasPrefix(err.Error(), "config "+path+": ") {
		t.Errorf("err = %v, want config %s: <os error>", err, path)
	}
}

func TestLoadConfigErrors(t *testing.T) {
	tests := []struct{ body, want string }{
		{`{"repositories": "a/b"}`, "cannot unmarshal"},
		{`{"concurrency": "2"}`, "cannot unmarshal"},
		{`{"concurrency": 2.5}`, "cannot unmarshal"},
		{`not json`, "invalid character"},
		{`{"repositories": ["a/b/c"]}`, `repository "a/b/c" is not owner/name`},
		{`{"repositories": ["foo"]}`, `repository "foo" is not owner/name`},
		{`{"repositories": ["/b"]}`, `repository "/b" is not owner/name`},
		{`{"repositories": ["a/"]}`, `repository "a/" is not owner/name`},
		{`{"repositories": ["a /b"]}`, `repository "a /b" is not owner/name`},
		{"{\"repositories\": [\"a\u00a0x/b\"]}", `repository "a\u00a0x/b" is not owner/name`}, // %q escapes U+00A0
		{`{"repositories": ["a/b", "c/d", "a/b"]}`, `duplicate repository "a/b"`},
		{`{"concurrency": 0}`, "concurrency must be positive, got 0"},
		{`{"concurrency": -1}`, "concurrency must be positive, got -1"},
		{`{"quiet_period": "-1m"}`, `quiet_period must be a non-negative duration such as "5m", got "-1m"`},
		{`{"quiet_period": "soon"}`, `quiet_period must be a non-negative duration such as "5m", got "soon"`},
		{`{"quiet_period": 300}`, `quiet_period must be a duration string`},
		{`{"auto_review_max_age": "-1h"}`, `auto_review_max_age must be a non-negative duration such as "168h", got "-1h"`},
		{`{"auto_review_max_age": "abc"}`, `auto_review_max_age must be a non-negative duration such as "168h", got "abc"`},
		{`{"auto_review_max_age": 7}`, "cannot unmarshal"},
	}
	for _, tt := range tests {
		path := writeConfig(t, tt.body)
		_, err := loadConfig(path)
		if err == nil || !strings.HasPrefix(err.Error(), "config "+path+": ") || !strings.Contains(err.Error(), tt.want) {
			t.Errorf("%s: err = %v, want prefix %q and %q", tt.body, err, "config "+path+": ", tt.want)
		}
	}
}

func TestLoadConfigStepsDefault(t *testing.T) {
	cfg, err := loadConfig(writeConfig(t, `{"repositories": ["a/b"]}`))
	if err != nil {
		t.Fatal(err)
	}
	want := config{}.Steps
	want.CodeReview = stepConfig{Agent: "claude", Prompt: codeReviewPrompt}
	want.SecurityReview = stepConfig{Agent: "claude", Prompt: securityReviewPrompt}
	want.ArchitecturalReview = stepConfig{Agent: "claude", Prompt: architecturalReviewPrompt}
	want.RiskAssessment = stepConfig{Agent: "claude", Prompt: riskPrompt}
	want.Reconciliation = stepConfig{Agent: "claude", Prompt: reconciliationPrompt}
	want.Validation = stepConfig{Agent: "claude", Prompt: validationPrompt}
	want.Chat = chatConfig{Prompt: chatPrompt}
	if !cfg.ValidateIssues {
		t.Error("validate_issues is off by default")
	}
	if cfg.Steps != want {
		t.Errorf("steps = %+v, want claude with the built-in prompts", cfg.Steps)
	}
}

func TestLoadConfigReconciliationAgentDefault(t *testing.T) {
	for _, tc := range []struct{ name, steps, want string }{
		{"codex-only", `"code_review": {"agent": "codex"}, "security_review": {"agent": "codex"}, "risk_assessment": {"agent": "codex"}`, "codex"},
		{"mixed", `"code_review": {"agent": "codex"}`, "claude"},
		{"explicit wins", `"code_review": {"agent": "codex"}, "security_review": {"agent": "codex"}, "risk_assessment": {"agent": "codex"}, "reconciliation": {"agent": "claude"}`, "claude"},
		{"entry without agent", `"code_review": {"agent": "codex"}, "security_review": {"agent": "codex"}, "risk_assessment": {"agent": "codex"}, "reconciliation": {"model": "m"}`, "codex"},
	} {
		cfg, err := loadConfig(writeConfig(t, `{"steps": {`+tc.steps+`}}`))
		if err != nil || cfg.Steps.Reconciliation.Agent != tc.want {
			t.Errorf("%s: reconciliation agent = %q, %v; want %q", tc.name, cfg.Steps.Reconciliation.Agent, err, tc.want)
		}
	}
}

func TestLoadConfigArchitecturalReviewAgentDefault(t *testing.T) {
	three := `"code_review": {"agent": "codex"}, "security_review": {"agent": "codex"}, "risk_assessment": {"agent": "codex"}`
	for _, tc := range []struct{ name, steps, want string }{
		{"codex-only", three, "codex"},
		{"mixed", `"code_review": {"agent": "codex"}`, "claude"},
		{"explicit wins", three + `, "architectural_review": {"agent": "claude"}`, "claude"},
		{"entry without agent", three + `, "architectural_review": {"model": "m"}`, "codex"},
		{"reconciliation not compared", three + `, "reconciliation": {"agent": "claude"}`, "codex"},
	} {
		cfg, err := loadConfig(writeConfig(t, `{"steps": {`+tc.steps+`}}`))
		if err != nil || cfg.Steps.ArchitecturalReview.Agent != tc.want || cfg.Steps.ArchitecturalReview.Prompt != architecturalReviewPrompt {
			t.Errorf("%s: architectural review agent = %q, %v; want %q", tc.name, cfg.Steps.ArchitecturalReview.Agent, err, tc.want)
		}
	}
}

func TestLoadConfigStepsOverride(t *testing.T) {
	path := writeConfig(t, `{"steps": {"security_review": {"agent": "codex", "prompt_file": "prompts/sec.md", "model": "gpt-5"}, "risk_assessment": {"agent": "codex"}, "lint": {"agent": "x"}}}`)
	if err := os.MkdirAll(filepath.Join(filepath.Dir(path), "prompts"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "prompts", "sec.md"), []byte("MY PROMPT"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(path)
	if err != nil {
		t.Fatal(err)
	}
	if want := (stepConfig{Agent: "codex", PromptFile: "prompts/sec.md", Model: "gpt-5", Prompt: "MY PROMPT"}); cfg.Steps.SecurityReview != want {
		t.Errorf("security_review = %+v, want %+v", cfg.Steps.SecurityReview, want)
	}
	if want := (stepConfig{Agent: "claude", Prompt: codeReviewPrompt}); cfg.Steps.CodeReview != want {
		t.Errorf("code_review = %+v, want the default", cfg.Steps.CodeReview)
	}
	if want := (stepConfig{Agent: "codex", Prompt: riskPrompt}); cfg.Steps.RiskAssessment != want {
		t.Errorf("risk_assessment = %+v, want %+v", cfg.Steps.RiskAssessment, want)
	}
}

func TestLoadConfigChat(t *testing.T) {
	path := writeConfig(t, `{"steps": {"code_review": {"agent": "codex"}, "security_review": {"agent": "codex"}, "risk_assessment": {"agent": "codex"}, "chat": {"prompt_file": "chat.md"}}}`)
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "chat.md"), []byte("ASK ME"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := loadConfig(path)
	if want := (chatConfig{PromptFile: "chat.md", Prompt: "ASK ME"}); err != nil || cfg.Steps.Chat != want {
		t.Errorf("chat = %+v, %v; want %+v", cfg.Steps.Chat, err, want)
	}
	if cfg.Steps.Reconciliation.Agent != "codex" { // chat stays out of the one-agent rule
		t.Errorf("reconciliation agent = %q, want codex", cfg.Steps.Reconciliation.Agent)
	}
}

func TestLoadConfigStepsErrors(t *testing.T) {
	path := writeConfig(t, `{}`)
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "empty.md"), []byte(" \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tests := []struct{ body, want string }{
		{`{"steps": {"code_review": {"agent": "gpt"}}}`, `steps.code_review.agent must be "claude" or "codex", got "gpt"`},
		{`{"steps": {"security_review": {"agent": ""}}}`, `steps.security_review.agent must be "claude" or "codex", got ""`},
		{`{"steps": {"code_review": {"prompt_file": "nope.md"}}}`, "steps.code_review.prompt_file: open "},
		{`{"steps": {"security_review": {"prompt_file": "empty.md"}}}`, "steps.security_review.prompt_file: empty.md is empty"},
		{`{"steps": {"risk_assessment": {"agent": "gpt"}}}`, `steps.risk_assessment.agent must be "claude" or "codex", got "gpt"`},
		{`{"steps": {"risk_assessment": {"prompt_file": "nope.md"}}}`, "steps.risk_assessment.prompt_file: open "},
		{`{"steps": {"code_review": {"model": "-x"}}}`, `steps.code_review.model must not start with "-" or contain whitespace or control characters, got "-x"`},
		{`{"steps": {"security_review": {"model": "a b"}}}`, `steps.security_review.model must not start with "-" or contain whitespace or control characters, got "a b"`},
		{`{"steps": {"risk_assessment": {"model": "a\u0007"}}}`, `steps.risk_assessment.model must not start with "-" or contain whitespace or control characters, got "a\a"`},
		{`{"steps": {"reconciliation": {"agent": "gpt"}}}`, `steps.reconciliation.agent must be "claude" or "codex", got "gpt"`},
		{`{"steps": {"reconciliation": {"prompt_file": "nope.md"}}}`, "steps.reconciliation.prompt_file: open "},
		{`{"steps": {"reconciliation": {"model": "--x"}}}`, `steps.reconciliation.model must not start with "-" or contain whitespace or control characters, got "--x"`},
		{`{"steps": {"architectural_review": {"agent": "gpt"}}}`, `steps.architectural_review.agent must be "claude" or "codex", got "gpt"`},
		{`{"steps": {"architectural_review": {"prompt_file": "nope.md"}}}`, "steps.architectural_review.prompt_file: open "},
		{`{"steps": {"architectural_review": {"model": "-m"}}}`, `steps.architectural_review.model must not start with "-" or contain whitespace or control characters, got "-m"`},
		{`{"steps": {"code_review": {"model": 4}}}`, "json: cannot unmarshal number into Go struct field"},
		{`{"steps": {"chat": {"agent": "codex"}}}`, "steps.chat takes only prompt_file"},
		{`{"steps": {"chat": {"prompt_file": "chat.md", "model": "sonnet"}}}`, "steps.chat takes only prompt_file"},
		{`{"steps": {"chat": {"prompt_file": "nope.md"}}}`, "steps.chat.prompt_file: open "},
		{`{"steps": {"chat": {"prompt_file": "empty.md"}}}`, "steps.chat.prompt_file: empty.md is empty"},
	}
	for _, tt := range tests {
		if err := os.WriteFile(path, []byte(tt.body), 0o600); err != nil {
			t.Fatal(err)
		}
		_, err := loadConfig(path)
		if err == nil || !strings.HasPrefix(err.Error(), "config "+path+": "+tt.want) {
			t.Errorf("%s: err = %v, want prefix %q", tt.body, err, "config "+path+": "+tt.want)
		}
	}
}

func TestLoadConfigQuietPeriod(t *testing.T) {
	for body, want := range map[string]time.Duration{`{}`: 5 * time.Minute, `{"quiet_period": "90s"}`: 90 * time.Second, `{"quiet_period": "0s"}`: 0} {
		cfg, err := loadConfig(writeConfig(t, body))
		if err != nil || cfg.QuietPeriod.Duration != want {
			t.Errorf("%s: quiet period %v, %v; want %v", body, cfg.QuietPeriod, err, want)
		}
	}
}

func TestLoadConfigAutoReviewMaxAge(t *testing.T) {
	for body, want := range map[string]time.Duration{`{}`: 168 * time.Hour, `{"auto_review_max_age": "24h"}`: 24 * time.Hour, `{"auto_review_max_age": "0s"}`: 0} {
		cfg, err := loadConfig(writeConfig(t, body))
		if err != nil || cfg.autoReviewMaxAge != want {
			t.Errorf("%s: max age %v, %v; want %v", body, cfg.autoReviewMaxAge, err, want)
		}
	}
}

func TestLoadConfigSkipValid(t *testing.T) {
	cfg, err := loadConfig(writeConfig(t, `{"skip": [{"label": "^dependencies$"}, {"title": "^Bump ", "extra": 1}, {"author": "^app/dependabot$"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Skip) != 3 || cfg.Skip[0].Label != "^dependencies$" || cfg.Skip[1].Title != "^Bump " || cfg.Skip[2].Author != "^app/dependabot$" {
		t.Fatalf("skip = %+v", cfg.Skip)
	}
	for i, r := range cfg.Skip {
		if r.re == nil {
			t.Errorf("skip[%d] not compiled", i)
		}
	}
	for _, body := range []string{`{}`, `{"skip": []}`} {
		if cfg, err := loadConfig(writeConfig(t, body)); err != nil || len(cfg.Skip) != 0 {
			t.Errorf("%s: skip = %v, err = %v", body, cfg.Skip, err)
		}
	}
}

func TestLoadConfigSkipInvalid(t *testing.T) {
	for _, c := range []struct{ body, want string }{
		{`{"skip": [{"label": "a"}, {"label": "b"}, {"title": "("}]}`, `: skip[2].title: invalid regular expression "(": `},
		{`{"skip": [{"author": "a"}, {}]}`, `: skip[1]: must set exactly one of "label", "title" or "author"`},
		{`{"skip": [{"label": "a", "title": "b"}]}`, `: skip[0]: must set exactly one of`},
		{`{"skip": [{"title": ""}]}`, `: skip[0]: must set exactly one of`},
	} {
		_, err := loadConfig(writeConfig(t, c.body))
		if err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: err = %v, want %q", c.body, err, c.want)
		}
	}
}

func TestMatchSkip(t *testing.T) {
	cfg, err := loadConfig(writeConfig(t, `{"skip": [
		{"label": "^dependencies$"}, {"title": "deps"}, {"title": "^Bump "}, {"author": "^app/dependabot$"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name string
		pr   pullRequest
		want string
	}{
		{"label", pullRequest{Title: "x", Labels: []string{"go", "dependencies"}}, `label "dependencies" matches rule skip[0] ^dependencies$`},
		{"title", pullRequest{Title: "Bump foo"}, "title matches rule skip[2] ^Bump "},
		{"author", pullRequest{Title: "x", Author: "app/dependabot"}, `author "app/dependabot" matches rule skip[3] ^app/dependabot$`},
		{"no match", pullRequest{Title: "bump foo", Author: "dependabot[bot]", Labels: []string{"dependencies-x"}}, ""},
		{"first rule wins", pullRequest{Title: "Bump deps", Author: "app/dependabot", Labels: []string{"dependencies"}}, `label "dependencies" matches rule skip[0] ^dependencies$`},
		{"unanchored", pullRequest{Title: "chore(deps): x"}, "title matches rule skip[1] deps"},
		{"no labels", pullRequest{Title: "Bump foo", Author: "alice"}, "title matches rule skip[2] ^Bump "},
	} {
		if got, _ := matchSkip(cfg.Skip, c.pr); got != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
	if got, i := matchSkip(nil, pullRequest{Title: "Bump"}); got != "" || i != -1 {
		t.Errorf("no rules: got %q", got)
	}
}

func TestLoadConfigSkillsDir(t *testing.T) {
	path := writeConfig(t, `{}`)
	cdir := filepath.Dir(path)
	home := t.TempDir()
	t.Setenv("HOME", home)
	for _, d := range []string{filepath.Join(home, "x"), filepath.Join(cdir, "rel")} {
		if err := os.Mkdir(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cdir, "file"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{`""`: "", `"~/x"`: filepath.Join(home, "x"), `"~"`: home, `"rel"`: filepath.Join(cdir, "rel"),
		strconv.Quote(cdir): cdir} {
		if err := os.WriteFile(path, []byte(`{"skills_dir": `+in+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if cfg, err := loadConfig(path); err != nil || cfg.SkillsDir != want {
			t.Errorf("skills_dir %s: got %q, %v; want %q", in, cfg.SkillsDir, err, want)
		}
	}
	for in, want := range map[string]string{
		`"nope"`: "skills_dir: stat " + filepath.Join(cdir, "nope") + ": no such file or directory",
		`"file"`: "skills_dir: " + filepath.Join(cdir, "file") + " is not a directory",
	} {
		if err := os.WriteFile(path, []byte(`{"skills_dir": `+in+`}`), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, err := loadConfig(path); err == nil || err.Error() != "config "+path+": "+want {
			t.Errorf("skills_dir %s: err = %v, want %q", in, err, want)
		}
	}
}
