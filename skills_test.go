package main

import (
	"bytes"
	"context"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// streamResult is a claude result event; the json output prints it alone, stream-json as the last event.
const streamResult = `{"type":"result","is_error":false,"result":"ok","total_cost_usd":0.1,"num_turns":3,"usage":{"input_tokens":5,"output_tokens":2},` +
	`"modelUsage":{"claude-opus":{"inputTokens":5,"outputTokens":2,"costUSD":0.1}},` +
	`"structured_output":{"summary":"Adds a.","findings":[{"severity":"High","file":"a.go","line":4,"description":"bug"}]}}`

// streamAgent installs a fake claude that prints events, then result, when called with stream-json, and only
// result otherwise. It returns the recording dir of fakeAgent.
func streamAgent(t *testing.T, result string, events ...string) string {
	body := "if grep -q stream-json $rec/args; then printf '%s\\n' '{\"type\":\"system\",\"subtype\":\"init\"}'"
	for _, e := range append(events, result) {
		body += " '" + e + "'"
	}
	return fakeAgent(t, "claude", body+"; else echo '"+result+"'; fi")
}

func skillUse(id, skill string) string {
	return `{"type":"assistant","message":{"content":[{"type":"text","text":"hm"},{"type":"tool_use","id":"` + id +
		`","name":"Skill","input":{"skill":"` + skill + `","args":"SECRETARGS"}}]}}`
}

func skillResult(id string, isError bool) string {
	e := "false"
	if isError {
		e = "true"
	}
	return `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"` + id + `","is_error":` + e + `,"content":"Launching skill"}]}}`
}

// runCodeReview runs the code review step of the real workflow built from cfg on PR o/r#12 and returns
// the recorded CLI arguments and the skill lines of the debug buffer, oldest first.
func runCodeReview(t *testing.T, cfg config, rec string) (args, lines []string) {
	t.Helper()
	debugClear()
	t.Cleanup(debugClear)
	w := newWorkflow(cfg, fixedPolicy(t, "", nil), runAgent)
	ws := workspace{Dir: t.TempDir(), Tmp: t.TempDir(), Policy: resolvePolicy(nil, cfg)}
	if _, err := w.codeReview(context.Background(), pullRequest{Repo: "o/r", Number: 12}, ws); err != nil {
		t.Fatal(err)
	}
	for _, e := range slices.Backward(debugLines()) {
		if e.Source == "skill" {
			lines = append(lines, e.Text)
		}
	}
	if rec != "" {
		args = strings.Split(strings.TrimSuffix(readFile(t, rec+"/args"), "\x00"), "\x00")
	}
	return args, lines
}

func skillsConfig(t *testing.T) config {
	cfg := defaultConfig()
	cfg.SkillsDir, cfg.ShowDebug = skillsFolder(t), true
	return cfg
}

func TestSkillLines(t *testing.T) {
	rec := streamAgent(t, streamResult,
		skillUse("t1", "myreview:s1"), skillResult("t1", false),
		skillUse("t2", `<script>alert(1)</script>\u0001`), skillResult("t2", true),
		skillUse("t3", "myreview:s1"), skillResult("other", false),
		skillUse("t4", "myreview:s2"), skillResult("t4", false))
	cfg := skillsConfig(t)
	cfg.Steps.CodeReview.Model = "sonnet"
	args, lines := runCodeReview(t, cfg, rec)
	if i := slices.Index(args, "--output-format"); i < 0 || !slices.Equal(args[i:i+4], []string{"--output-format", "stream-json", "--verbose", "--json-schema"}) {
		t.Errorf("args = %q", args)
	}
	want := []string{
		"o/r#12 code review: skill myreview:s1 loaded",
		"o/r#12 code review: skill <script>alert(1)</script> refused",
		"o/r#12 code review: skill myreview:s1 no result",
		"o/r#12 code review: skill myreview:s2 loaded",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("skill lines = %q\nwant %q", lines, want)
	}
	var page bytes.Buffer
	if err := debugTmpl.Execute(&page, debugLines()); err != nil {
		t.Fatal(err)
	}
	if html := page.String(); strings.Contains(html, "<script>alert") || !strings.Contains(html, "&lt;script&gt;alert(1)&lt;/script&gt;") || strings.Contains(html, "SECRETARGS") {
		t.Errorf("debug page does not escape the skill name or shows the arguments:\n%s", html)
	}
	for _, e := range debugLines() {
		if strings.Contains(e.Text, "SECRETARGS") {
			t.Errorf("arguments in the buffer: %q", e.Text)
		}
	}
}

func TestSkillLinesNoCallAndDenial(t *testing.T) {
	_, lines := runCodeReview(t, skillsConfig(t), streamAgent(t, streamResult))
	if want := []string{"o/r#12 code review: no skill called"}; !slices.Equal(lines, want) {
		t.Errorf("no call: lines = %q", lines)
	}
	denied := strings.Replace(streamResult, `"result":"ok"`, `"result":"ok","permission_denials":[{"tool_name":"Skill","tool_use_id":"t1","tool_input":{"skill":"x"}}]`, 1)
	_, lines = runCodeReview(t, skillsConfig(t), streamAgent(t, denied, skillUse("t1", "myreview:s1"), skillResult("t1", false)))
	if want := []string{"o/r#12 code review: skill myreview:s1 refused"}; !slices.Equal(lines, want) {
		t.Errorf("denied: lines = %q", lines)
	}
	// A line over the limit is discarded, so its call has no result.
	huge := `{"type":"user","message":{"content":[{"type":"tool_result","tool_use_id":"t1","content":"` + strings.Repeat("x", maxAgentOutput) + `"}]}}`
	_, lines = runCodeReview(t, skillsConfig(t), streamAgent(t, streamResult, skillUse("t1", "myreview:s1"), huge))
	if want := []string{"o/r#12 code review: skill myreview:s1 no result"}; !slices.Equal(lines, want) {
		t.Errorf("huge result: lines = %q", lines)
	}
}

func TestSkillLinesOff(t *testing.T) {
	events := []string{skillUse("t1", "myreview:s1"), skillResult("t1", false)}
	for name, cfg := range map[string]func(config) config{
		"no skills_dir": func(c config) config { c.SkillsDir = ""; return c },
		"setting off":   func(c config) config { c.ShowDebug = false; return c },
		"codex": func(c config) config {
			c.Steps.CodeReview.Agent = "codex"
			return c
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := cfg(skillsConfig(t))
			rec := streamAgent(t, streamResult, events...)
			if c.Steps.CodeReview.Agent == "codex" {
				rec = fakeAgent(t, "codex", `echo '{"summary":"s","findings":[]}' > "$out"`)
			}
			args, lines := runCodeReview(t, c, rec)
			if len(lines) != 0 || slices.Contains(args, "stream-json") || slices.Contains(args, "--verbose") {
				t.Errorf("lines %q, args %q", lines, args)
			}
			if i := slices.Index(args, "--output-format"); c.Steps.CodeReview.Agent == "claude" && (i < 0 || args[i+1] != "json") {
				t.Errorf("args = %q, want --output-format json", args)
			}
		})
	}
}

// TestStreamMatchesJSON runs the same result event through the json and the stream-json output.
func TestStreamMatchesJSON(t *testing.T) {
	for name, result := range map[string]string{
		"ok":            streamResult,
		"is_error":      `{"type":"result","is_error":true,"result":"Not logged in","usage":{"input_tokens":1}}`,
		"no structured": `{"type":"result","is_error":false,"result":"hi"}`,
		"bad findings":  `{"type":"result","structured_output":{"summary":"s","findings":[{"severity":"Severe","file":"a","line":1,"description":"d"}]}}`,
	} {
		t.Run(name, func(t *testing.T) {
			streamAgent(t, result, skillUse("t1", "myreview:s1"), skillResult("t1", false))
			dir, skills := t.TempDir(), skillsFolder(t)
			plain, plainErr := runAgent(context.Background(), "claude", "x", dir, t.TempDir(), "code-review", nil, skills, "", false)
			stream, streamErr := runAgent(context.Background(), "claude", "x", dir, t.TempDir(), "code-review", nil, skills, "", true)
			if plain.SkillsWatched || !stream.SkillsWatched || len(stream.Skills) != 1 {
				t.Errorf("watched %v/%v, skills %+v", plain.SkillsWatched, stream.SkillsWatched, stream.Skills)
			}
			stream.Skills, stream.SkillsWatched = nil, false
			if !reflect.DeepEqual(plain, stream) || (plainErr == nil) != (streamErr == nil) || (plainErr != nil && plainErr.Error() != streamErr.Error()) {
				t.Errorf("json %s, %v\nstream %s, %v", js(plain), plainErr, js(stream), streamErr)
			}
		})
	}
	// No result line: the failure of an empty json output.
	fakeAgent(t, "claude", `true`)
	plain, plainErr := runAgent(context.Background(), "claude", "x", t.TempDir(), t.TempDir(), "code-review", nil, skillsFolder(t), "", false)
	fakeAgent(t, "claude", `echo '{"type":"system"}'`)
	stream, streamErr := runAgent(context.Background(), "claude", "x", t.TempDir(), t.TempDir(), "code-review", nil, skillsFolder(t), "", true)
	if plainErr == nil || streamErr == nil || plainErr.Error() != streamErr.Error() || plain.ErrorKind != stream.ErrorKind {
		t.Errorf("no result: json %v %q, stream %v %q", plainErr, plain.ErrorKind, streamErr, stream.ErrorKind)
	}
}

func TestSkillLinesCancelled(t *testing.T) {
	debugClear()
	t.Cleanup(debugClear)
	streamAgent(t, streamResult, skillUse("t1", "myreview:s1"))
	cfg := skillsConfig(t)
	w := newWorkflow(cfg, fixedPolicy(t, "", nil), runAgent)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := w.codeReview(ctx, pullRequest{Repo: "o/r", Number: 12}, workspace{Dir: t.TempDir(), Tmp: t.TempDir(), Policy: resolvePolicy(nil, cfg)}); err == nil {
		t.Fatal("cancelled run succeeded")
	}
	if lines := debugLines(); len(lines) != 0 {
		t.Errorf("cancelled run logged %+v", lines)
	}
}
