package main

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
)

type config struct {
	Repositories []string `json:"repositories"`
	Concurrency  int      `json:"concurrency"`
	QuietPeriod  duration `json:"quiet_period"`
	// AutoReviewMaxAge is the raw auto_review_max_age; loadConfig parses it into autoReviewMaxAge.
	AutoReviewMaxAge string `json:"auto_review_max_age"`
	autoReviewMaxAge time.Duration
	Steps            struct {
		CodeReview          stepConfig `json:"code_review"`
		SecurityReview      stepConfig `json:"security_review"`
		ArchitecturalReview stepConfig `json:"architectural_review"`
		RiskAssessment      stepConfig `json:"risk_assessment"`
		Reconciliation      stepConfig `json:"reconciliation"`
		Validation          stepConfig `json:"validation"`
		Chat                chatConfig `json:"chat"`
	} `json:"steps"`
	Skip []skipRule `json:"skip"`
	// SkillsDir is the folder of skills the Claude agent may use, an absolute path after parseConfig; "" is off.
	SkillsDir    string `json:"skills_dir"`
	skillsDirRaw string // skills_dir as written in the file, for the Settings page
	ShowDebug    bool   `json:"show_debug"`   // the Debug page and the collection of JS errors
	AutoReview   bool   `json:"auto_review"`  // false: PRs are reviewed only when the user clicks Run or Re-run
	ShowOwnPRs   bool   `json:"show_own_prs"` // false: the user's own PRs are not on the dashboard and are reviewed only on demand
	// ValidateIssues runs the validation step after reconciliation; true when absent.
	ValidateIssues bool `json:"validate_issues"`
	// CollectCommentStats shows the 👍/👎 usefulness marks on the "What to check" rows.
	CollectCommentStats bool `json:"collect_comment_stats"`
}

// skipRule skips pull requests whose label, title or author matches a regular expression; exactly one field is set.
type skipRule struct {
	Label  string `json:"label"`
	Title  string `json:"title"`
	Author string `json:"author"`
	re     *regexp.Regexp
}

// matchSkip returns why the first matching rule skips pr and that rule's index, or "" and -1 when no rule matches.
func matchSkip(rules []skipRule, pr pullRequest) (string, int) {
	for i, r := range rules {
		switch {
		case r.Label != "":
			for _, l := range pr.Labels {
				if r.re.MatchString(l) {
					return fmt.Sprintf("label %q matches rule skip[%d] %s", l, i, r.Label), i
				}
			}
		case r.Title != "":
			if r.re.MatchString(pr.Title) {
				return fmt.Sprintf("title matches rule skip[%d] %s", i, r.Title), i
			}
		case r.re.MatchString(pr.Author):
			return fmt.Sprintf("author %q matches rule skip[%d] %s", pr.Author, i, r.Author), i
		}
	}
	return "", -1
}

// stepConfig selects the agent and prompt of one agent step (BR-15).
type stepConfig struct {
	Agent      string `json:"agent"`
	PromptFile string `json:"prompt_file"`
	Model      string `json:"model"` // "": the agent's default, see stepModel
	Prompt     string `json:"-"`     // the prompt text: the embedded default or the content of PromptFile
}

// chatConfig is steps.chat: only the prompt; the chat uses the agent and model of the review it is about.
type chatConfig struct {
	PromptFile   string           `json:"prompt_file"`
	Agent, Model *json.RawMessage // refused when present
	Prompt       string           `json:"-"` // the embedded default or the content of PromptFile
}

// duration is a time.Duration read from a Go duration string such as "5m".
type duration struct{ time.Duration }

func (d *duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return fmt.Errorf("quiet_period must be a duration string such as \"5m\"")
	}
	v, err := time.ParseDuration(s)
	if err != nil || v < 0 {
		return fmt.Errorf("quiet_period must be a non-negative duration such as \"5m\", got %q", s)
	}
	d.Duration = v
	return nil
}

// loadConfig reads and validates the JSON config file at path.
func loadConfig(path string) (config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return defaultConfig(), fmt.Errorf("config %s: %w", path, err)
	}
	return parseConfig(path, data, func(rel string) ([]byte, error) { return os.ReadFile(filepath.Join(filepath.Dir(path), rel)) })
}

// defaultConfig is the config before the file is applied.
func defaultConfig() config {
	cfg := config{Concurrency: 2, QuietPeriod: duration{5 * time.Minute}, AutoReviewMaxAge: "168h", AutoReview: true, ValidateIssues: true}
	cfg.Steps.CodeReview = stepConfig{Agent: "claude", Prompt: codeReviewPrompt}
	cfg.Steps.SecurityReview = stepConfig{Agent: "claude", Prompt: securityReviewPrompt}
	cfg.Steps.ArchitecturalReview = stepConfig{Agent: "claude", Prompt: architecturalReviewPrompt}
	cfg.Steps.RiskAssessment = stepConfig{Agent: "claude", Prompt: riskPrompt}
	cfg.Steps.Reconciliation = stepConfig{Agent: "claude", Prompt: reconciliationPrompt}
	cfg.Steps.Validation = stepConfig{Agent: "claude", Prompt: validationPrompt}
	cfg.Steps.Chat = chatConfig{Prompt: chatPrompt}
	return cfg
}

// parseConfig validates data, the config file at path; readPrompt reads a prompt_file relative to path's dir.
func parseConfig(path string, data []byte, readPrompt func(rel string) ([]byte, error)) (config, error) {
	cfg := defaultConfig()
	cfg.Steps.ArchitecturalReview.Agent, cfg.Steps.Reconciliation.Agent, cfg.Steps.Validation.Agent = "", "", "" // set below when the file leaves them out
	var err error
	// loadPrompt sets *prompt to the content of steps.<name>.prompt_file, when set.
	loadPrompt := func(name, file string, prompt *string) error {
		if file == "" {
			return nil
		}
		b, err := readPrompt(file)
		if err == nil && strings.TrimSpace(string(b)) == "" {
			err = fmt.Errorf("%s is empty", file)
		}
		if err != nil {
			return fmt.Errorf("config %s: steps.%s.prompt_file: %w", path, name, err)
		}
		*prompt = string(b)
		return nil
	}
	if err := json.Unmarshal(data, &cfg); err != nil {
		cfg.Steps.ArchitecturalReview.Agent, cfg.Steps.Reconciliation.Agent, cfg.Steps.Validation.Agent = "claude", "claude", "claude"
		return cfg, fmt.Errorf("config %s: %w", path, err)
	}
	s := &cfg.Steps
	for _, sc := range []*stepConfig{&s.ArchitecturalReview, &s.Reconciliation, &s.Validation} {
		if sc.Agent == "" {
			// Follows the other steps when they share one agent, so a codex-only config stays codex-only.
			sc.Agent = "claude"
			if a := s.CodeReview.Agent; a == s.SecurityReview.Agent && a == s.RiskAssessment.Agent {
				sc.Agent = a
			}
		}
	}
	if cfg.autoReviewMaxAge, err = time.ParseDuration(cfg.AutoReviewMaxAge); err != nil || cfg.autoReviewMaxAge < 0 {
		return cfg, fmt.Errorf("config %s: auto_review_max_age must be a non-negative duration such as \"168h\", got %q", path, cfg.AutoReviewMaxAge)
	}
	seen := make(map[string]bool, len(cfg.Repositories))
	for _, repo := range cfg.Repositories {
		owner, name, ok := strings.Cut(repo, "/")
		if !ok || owner == "" || name == "" || strings.Contains(name, "/") || strings.IndexFunc(repo, unicode.IsSpace) >= 0 {
			return cfg, fmt.Errorf("config %s: repository %q is not owner/name", path, repo)
		}
		if seen[repo] {
			return cfg, fmt.Errorf("config %s: duplicate repository %q", path, repo)
		}
		seen[repo] = true
	}
	if cfg.Concurrency < 1 {
		return cfg, fmt.Errorf("config %s: concurrency must be positive, got %d", path, cfg.Concurrency)
	}
	for i := range cfg.Skip {
		r := &cfg.Skip[i]
		field, pattern, set := "", "", 0
		for _, f := range []struct{ name, value string }{{"label", r.Label}, {"title", r.Title}, {"author", r.Author}} {
			if f.value != "" {
				field, pattern, set = f.name, f.value, set+1
			}
		}
		if set != 1 {
			return cfg, fmt.Errorf(`config %s: skip[%d]: must set exactly one of "label", "title" or "author"`, path, i)
		}
		re, err := regexp.Compile(pattern)
		if err != nil {
			return cfg, fmt.Errorf("config %s: skip[%d].%s: invalid regular expression %q: %w", path, i, field, pattern, err)
		}
		r.re = re
	}
	for name, sc := range map[string]*stepConfig{"code_review": &cfg.Steps.CodeReview, "security_review": &cfg.Steps.SecurityReview,
		"architectural_review": &cfg.Steps.ArchitecturalReview,
		"risk_assessment":      &cfg.Steps.RiskAssessment, "reconciliation": &cfg.Steps.Reconciliation,
		"validation": &cfg.Steps.Validation} {
		if sc.Agent != "claude" && sc.Agent != "codex" {
			return cfg, fmt.Errorf("config %s: steps.%s.agent must be \"claude\" or \"codex\", got %q", path, name, sc.Agent)
		}
		if err := checkModel(sc.Model); err != nil {
			return cfg, fmt.Errorf("config %s: steps.%s.model %w", path, name, err)
		}
		if err := loadPrompt(name, sc.PromptFile, &sc.Prompt); err != nil {
			return cfg, err
		}
	}
	if c := &cfg.Steps.Chat; c.Agent != nil || c.Model != nil {
		return cfg, fmt.Errorf("config %s: steps.chat takes only prompt_file", path)
	} else if err := loadPrompt("chat", c.PromptFile, &c.Prompt); err != nil {
		return cfg, err
	}
	cfg.skillsDirRaw = cfg.SkillsDir
	if cfg.SkillsDir != "" {
		if cfg.SkillsDir, err = resolveSkillsDir(path, cfg.SkillsDir); err != nil {
			return cfg, fmt.Errorf("config %s: skills_dir: %w", path, err)
		}
	}
	return cfg, nil
}

// checkModel refuses a model the CLI could read as a flag or split into arguments; "" is the default.
func checkModel(s string) error {
	if strings.HasPrefix(s, "-") || strings.IndexFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) >= 0 {
		return fmt.Errorf("must not start with \"-\" or contain whitespace or control characters, got %q", s)
	}
	return nil
}

// resolveSkillsDir expands a leading ~, resolves dir against the config file's directory and checks it is a directory.
func resolveSkillsDir(path, dir string) (string, error) {
	if dir == "~" || strings.HasPrefix(dir, "~/") {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		dir = filepath.Join(home, dir[1:])
	}
	if !filepath.IsAbs(dir) {
		dir = filepath.Join(filepath.Dir(path), dir)
	}
	dir, err := filepath.Abs(dir) // path itself may be relative
	if err != nil {
		return "", err
	}
	if fi, err := os.Stat(dir); err != nil {
		return "", err
	} else if !fi.IsDir() {
		return "", fmt.Errorf("%s is not a directory", dir)
	}
	return dir, nil
}
