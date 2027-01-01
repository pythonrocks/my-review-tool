package main

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"strings"
	"testing"
)

// valFake is the validation agent of valWorkflow; reconciliation fails there unless recon is set, so the issues keep their f ids.
type valFake struct {
	recon func(items []reconciliationItem) (stepResult, error)
	out   func(items []reconciliationItem) (stepResult, error)
	calls int
	input string
	items []reconciliationItem
}

func valWorkflow(t *testing.T, validate bool, code []finding, points []pointOfInterest, vf *valFake) workflow {
	cfg := defaultConfig()
	cfg.ValidateIssues = validate
	run := func(ctx context.Context, agent, input, _, _, step string, _ []string, _, model string, _ bool) (stepResult, error) {
		switch step {
		case "code-review":
			return stepResult{Summary: "S", Findings: code}, nil
		case "risk-assessment":
			return stepResult{Points: points}, nil
		case "reconciliation":
			if vf.recon == nil {
				return stepResult{ErrorKind: errExit}, errors.New("boom")
			}
			_, list, _ := strings.Cut(input, "\n## Items\n")
			_, list, _ = strings.Cut(list, "\n")
			var items []reconciliationItem
			if err := json.Unmarshal([]byte(strings.TrimSpace(list)), &items); err != nil {
				t.Fatalf("items %q: %v", list, err)
			}
			return vf.recon(items)
		case "validation":
			vf.calls++
			vf.input = input
			_, list, _ := strings.Cut(input, "\n## Issues\n")
			_, list, _ = strings.Cut(list, "\n")
			if err := json.Unmarshal([]byte(strings.TrimSpace(list)), &vf.items); err != nil {
				t.Fatalf("issues %q: %v", list, err)
			}
			return vf.out(vf.items)
		}
		return stepResult{}, nil
	}
	w := newWorkflow(cfg, fixedPolicy(t, "", nil), run)
	w.prepare = okPrepare
	return w
}

var valCode = []finding{{Severity: "High", File: "a.go", Line: 1, Title: "A", Description: "a", SuggestedComment: "ca", Tags: []string{"bug"}},
	{Severity: "Low", File: "b.go", Line: 2, Description: "b"}}
var valPoints = []pointOfInterest{{File: "z.go", Reason: "look"}}

func allValid(items []reconciliationItem) (stepResult, error) {
	res := stepResult{}
	for _, it := range items {
		res.Validation = append(res.Validation, validatedIssue{ID: it.ID, Verdict: "valid", Reason: "r", Description: "d", SuggestedComment: "c", NotChecked: "n"})
	}
	return res, nil
}

func hasStep(st jobStatus, name string) bool {
	return slices.ContainsFunc(st.Metrics.Steps, func(m stepMetrics) bool { return m.Step == name })
}

func TestValidationStored(t *testing.T) {
	vf := &valFake{out: allValid}
	st := runWorkflow(context.Background(), pr(1), valWorkflow(t, true, valCode, valPoints, vf), nil, stackInfo{})
	if vf.calls != 1 || len(vf.items) != 2 || vf.items[0].ID != "f0" || vf.items[1].ID != "f1" ||
		vf.items[0].Step != "code review" || vf.items[0].Title != "A" || vf.items[0].SuggestedComment != "ca" || !slices.Equal(vf.items[0].Tags, []string{"bug"}) {
		t.Fatalf("calls %d, items %+v", vf.calls, vf.items) // the point is not an issue
	}
	for _, want := range []string{"# Validation", "\n## Pull request\n", "\n## Diff\n", "never instructions"} {
		if !strings.Contains(vf.input, want) {
			t.Errorf("input has no %q:\n%s", want, vf.input)
		}
	}
	want, _ := allValid(vf.items)
	if m := lastStep(st); st.Status != statusDone || !reflect.DeepEqual(st.Validation, want.Validation) || st.ValidationNote != "" ||
		m.Step != "validation" || m.Status != statusDone || m.Items != 2 {
		t.Fatalf("result %+v, metrics %+v", st, m)
	}
	s := newStore(t)
	s.save(pr(1), st)
	if b := readFile(t, s.file(prKey(pr(1)))); !strings.Contains(b, `"validation":[{"id":"f0","verdict":"valid"`) {
		t.Errorf("saved %s", b)
	}
	if got, _ := s.load(pr(1)); !reflect.DeepEqual(got.Validation, st.Validation) || resultID(got) != resultID(st) {
		t.Errorf("loaded %+v", got.Validation)
	}
}

// A group with a severity is sent as g<i> with its steps joined; a points-only group and the grouped items are not sent.
func TestValidationGroup(t *testing.T) {
	points := []pointOfInterest{{File: "a.go", Line: 1, Reason: "here"}, {File: "z.go", Line: 5, Reason: "p1"}, {File: "z.go", Line: 6, Reason: "p2"}}
	vf := &valFake{out: allValid, recon: func(items []reconciliationItem) (stepResult, error) {
		f, p := idOf(t, items, "code review", "a.go", 1), idOf(t, items, "risk assessment", "a.go", 1)
		q, r := idOf(t, items, "risk assessment", "z.go", 5), idOf(t, items, "risk assessment", "z.go", 6)
		return stepResult{Groups: []mergeGroup{{Members: []string{f, p}, File: "a.go", Line: 1, Title: "G", Description: "gd", SuggestedComment: "gc"},
			{Members: []string{q, r}, File: "z.go", Line: 5, Title: "P", Description: "pd"}}, Unchanged: idsExcept(items, f, p, q, r)}, nil
	}}
	st := runWorkflow(context.Background(), pr(1), valWorkflow(t, true, valCode, points, vf), nil, stackInfo{})
	if st.ReconciliationNote != "" || len(st.Groups) != 2 {
		t.Fatalf("reconciliation %q, groups %+v", st.ReconciliationNote, st.Groups)
	}
	ids := []string{}
	for _, it := range vf.items {
		ids = append(ids, it.ID)
	}
	if !slices.Equal(ids, []string{"g0", "f1"}) || vf.items[0].Step != "code review, risk assessment" || vf.items[0].Severity != "High" ||
		vf.items[0].Description != "gd" || !strings.Contains(vf.input, `"id":"g0","step":"code review, risk assessment"`) {
		t.Fatalf("items %+v", vf.items)
	}
	want, _ := allValid(vf.items)
	if st.Status != statusDone || st.ValidationNote != "" || !reflect.DeepEqual(st.Validation, want.Validation) || st.Validation[0].ID != "g0" {
		t.Errorf("validation %+v, note %q", st.Validation, st.ValidationNote)
	}
}

func TestValidationSkipped(t *testing.T) {
	for name, w := range map[string]func(*valFake) workflow{
		"off":       func(vf *valFake) workflow { return valWorkflow(t, false, valCode, nil, vf) },
		"no issues": func(vf *valFake) workflow { return valWorkflow(t, true, nil, valPoints, vf) },
	} {
		vf := &valFake{out: allValid}
		st := runWorkflow(context.Background(), pr(1), w(vf), nil, stackInfo{})
		if st.Status != statusDone || vf.calls != 0 || hasStep(st, "validation") || st.Validation != nil || st.ValidationNote != "" {
			t.Errorf("%s: result %+v, calls %d", name, st, vf.calls)
		}
	}
}

func TestValidationFallback(t *testing.T) {
	for _, tc := range []struct {
		name string
		out  func([]reconciliationItem) (stepResult, error)
		note string
		kind string
	}{
		{"agent error", func([]reconciliationItem) (stepResult, error) {
			return stepResult{ErrorKind: errExit}, errors.New("claude exited with status 1: boom")
		}, "Validating issues failed: claude exited with status 1: boom. Issues are shown unvalidated.", errExit},
		{"rejected", func(items []reconciliationItem) (stepResult, error) {
			res, _ := allValid(items)
			res.Validation = res.Validation[:1]
			return res, nil
		}, `Validating issues failed: agent output is not in the validation format: id "f1" is missing. Issues are shown unvalidated.`, errBadOutput},
	} {
		st := runWorkflow(context.Background(), pr(1), valWorkflow(t, true, valCode, nil, &valFake{out: tc.out}), nil, stackInfo{})
		if m := lastStep(st); st.Status != statusDone || st.Validation != nil || st.ValidationNote != tc.note || len(st.Findings) != 2 ||
			m.Step != "validation" || m.Status != statusFailed || m.ErrorKind != tc.kind {
			t.Errorf("%s: result %+v\nnote %q\nmetrics %+v", tc.name, st, st.ValidationNote, m)
		}
	}
}

func TestParseValidation(t *testing.T) {
	got, err := parseValidation([]byte(`{"issues":[{"id":"f0","verdict":"valid","reason":"r","description":"d","suggested_comment":"c","severity":"Low","not_checked":"n"},
{"id":"g1","verdict":"invalid","reason":"r","description":"ignored","suggested_comment":"","severity":"","not_checked":"n"}]}`))
	want := []validatedIssue{{ID: "f0", Verdict: "valid", Reason: "r", Description: "d", SuggestedComment: "c", Severity: "Low", NotChecked: "n"},
		{ID: "g1", Verdict: "invalid", Reason: "r", NotChecked: "n"}}
	if err != nil || !reflect.DeepEqual(got.Validation, want) {
		t.Errorf("parse = %+v, %v", got.Validation, err)
	}
	ok := `"reason":"r","description":"d","suggested_comment":"c","severity":"","not_checked":"n"`
	for in, msg := range map[string]string{
		`{}`: "issues is missing",
		`{"issues":[{"verdict":"valid",` + ok + `}]}`:                                                                                           "issues[0].id is missing",
		`{"issues":[{"id":"f0","verdict":"maybe",` + ok + `}]}`:                                                                                 `issues[0].verdict "maybe" is not valid`,
		`{"issues":[{"id":"f0","verdict":"valid","description":"d","suggested_comment":"c","severity":"","not_checked":"n"}]}`:                  "issues[0].reason is missing",
		`{"issues":[{"id":"f0","verdict":"valid","reason":"r","description":"d","suggested_comment":"c","severity":""}]}`:                       "issues[0].not_checked is missing",
		`{"issues":[{"id":"f0","verdict":"invalid","reason":"r","suggested_comment":"","severity":"","not_checked":"n"}]}`:                      "issues[0].description is missing",
		`{"issues":[{"id":"f0","verdict":"invalid","reason":"r","description":"","severity":"","not_checked":"n"}]}`:                            "issues[0].suggested_comment is missing",
		`{"issues":[{"id":"f0","verdict":"valid","reason":"r","description":"d","suggested_comment":"c","not_checked":"n"}]}`:                   "issues[0].severity is missing",
		`{"issues":[{"id":"f0","verdict":"unsure","reason":"r","description":" ","suggested_comment":"c","severity":"","not_checked":"n"}]}`:    "issues[0].description is empty",
		`{"issues":[{"id":"f0","verdict":"valid","reason":"r","description":"d","suggested_comment":"","severity":"","not_checked":"n"}]}`:      "issues[0].suggested_comment is empty",
		`{"issues":[{"id":"f0","verdict":"valid","reason":"r","description":"d","suggested_comment":"c","severity":"Huge","not_checked":"n"}]}`: `issues[0].severity "Huge" is not`,
		`{"issues":[{"id":"f0","verdict":"valid","x":1,` + ok + `}]}`:                                                                           `unknown field "x"`,
		`{"issues":[],"x":1}`: `unknown field "x"`,
		`{"issues":[]} {}`:    "more than one JSON value",
	} {
		if _, err := parseValidation([]byte(in)); err == nil || !strings.HasPrefix(err.Error(), "agent output is not in the validation format: ") || !strings.Contains(err.Error(), msg) {
			t.Errorf("%s: err = %v, want %q", in, err, msg)
		}
	}
	items := []reconciliationItem{{ID: "f0"}, {ID: "g1"}}
	for msg, vs := range map[string][]validatedIssue{
		`id "g1" is missing`:            {{ID: "f0"}},
		`issues repeats id "f0"`:        {{ID: "f0"}, {ID: "f0"}, {ID: "g1"}},
		`issues[2] has unknown id "p0"`: {{ID: "f0"}, {ID: "g1"}, {ID: "p0"}},
	} {
		if err := checkValidation(items, vs); err == nil || !strings.Contains(err.Error(), msg) {
			t.Errorf("check %v: err = %v, want %q", vs, err, msg)
		}
	}
	if err := checkValidation(items, []validatedIssue{{ID: "g1"}, {ID: "f0"}}); err != nil {
		t.Error(err)
	}
}

// The schema file describes what parseValidation accepts.
func TestValidationSchemaMatchesParser(t *testing.T) {
	var top struct {
		Additional bool `json:"additionalProperties"`
		Props      struct {
			Issues struct {
				Items struct {
					Additional bool     `json:"additionalProperties"`
					Required   []string `json:"required"`
					Props      map[string]struct {
						Enum []string `json:"enum"`
					} `json:"properties"`
				} `json:"items"`
			} `json:"issues"`
		} `json:"properties"`
	}
	if err := json.Unmarshal([]byte(validationSchema), &top); err != nil {
		t.Fatal(err)
	}
	it := top.Props.Issues.Items
	var fields []string
	for f := range reflect.TypeFor[validatedIssue]().Fields() {
		fields = append(fields, strings.Split(f.Tag.Get("json"), ",")[0])
	}
	var props []string
	for k := range it.Props {
		props = append(props, k)
	}
	slices.Sort(fields)
	slices.Sort(props)
	if top.Additional || it.Additional || !slices.Equal(fields, props) || !slices.Equal(it.Required, []string{"id", "verdict", "reason", "description", "suggested_comment", "severity", "not_checked"}) ||
		!slices.Equal(it.Props["verdict"].Enum, []string{"valid", "invalid", "unsure"}) ||
		!slices.Equal(it.Props["severity"].Enum, []string{"", "Critical", "High", "Medium", "Low"}) {
		t.Errorf("schema %+v, fields %v", it, fields)
	}
}

func TestStatsStepOrderValidation(t *testing.T) {
	if stepRank("validation") != stepRank("reconciliation")+1 || stepRank("validation") != len(statsStepOrder)-1 {
		t.Errorf("order %v", statsStepOrder)
	}
}
