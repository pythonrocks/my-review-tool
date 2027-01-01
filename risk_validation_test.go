package main

import (
	"context"
	"reflect"
	"slices"
	"testing"
)

// valStatus is a done result for findings (ids f<i>) with its decision, and a point of interest, before validation.
func valStatus(findings ...taggedFinding) jobStatus {
	extra := []pointOfInterest{{File: "z.go", Line: 9, Reason: "look"}}
	return jobStatus{Status: statusDone, HeadSHA: "h", Threshold: "High", Findings: findings,
		riskDecision: decideRisk(findings, nil, extra, "High", nil)}
}

func vf(step, sev, file string) taggedFinding {
	return taggedFinding{Step: step, finding: finding{Severity: sev, File: file, Line: 1, Description: "d " + file}}
}

func verdict(id, v, sev string) validatedIssue {
	return validatedIssue{ID: id, Verdict: v, Reason: "r", Description: "rewritten " + id, SuggestedComment: "c", Severity: sev, NotChecked: "n"}
}

func listedIDs(st jobStatus) []string {
	var ids []string
	for _, it := range listedItems(newReport("", 0, st), st) {
		ids = append(ids, it.ID)
	}
	return ids
}

func TestApplyValidation(t *testing.T) {
	code, code2, low := vf("code review", "High", "a.go"), vf("code review", "High", "b.go"), vf("code review", "Low", "c.go")
	sec := vf("security review", "High", "s.go")
	for _, tc := range []struct {
		name      string
		findings  []taggedFinding
		verdicts  []validatedIssue
		rec, risk string
		last      string // the last rationale line
	}{
		{"all invalid", []taggedFinding{code, low}, []validatedIssue{verdict("f0", "invalid", ""), verdict("f1", "invalid", "")},
			recAutomated, "Low", "Validation: 2 issues invalid, risk Medium → Low."},
		{"one invalid, risk unchanged", []taggedFinding{code, code2}, []validatedIssue{verdict("f0", "invalid", ""), verdict("f1", "valid", "")},
			recHuman, "Medium", "Validation: 1 issue invalid."},
		{"downgrade", []taggedFinding{code, low}, []validatedIssue{verdict("f0", "valid", "Low"), verdict("f1", "unsure", "")},
			recAutomated, "Low", "Validation: 1 re-graded, risk Medium → Low."},
		{"upgrade", []taggedFinding{code, low}, []validatedIssue{verdict("f0", "valid", "Critical"), verdict("f1", "valid", "Low")},
			recHuman, "High", "Validation: 1 re-graded, risk Medium → High."},
		{"invalid and re-graded", []taggedFinding{code, low}, []validatedIssue{verdict("f0", "invalid", ""), verdict("f1", "valid", "Critical")},
			recHuman, "High", "Validation: 1 issue invalid, 1 re-graded, risk Medium → High."},
		{"nothing changed", []taggedFinding{code, low}, []validatedIssue{verdict("f0", "valid", "High"), verdict("f1", "valid", "")},
			recHuman, "Medium", "Risk Medium: human review required."},
		{"security invalid is unsure", []taggedFinding{sec}, []validatedIssue{verdict("f0", "invalid", "")},
			recHuman, "Medium", "Risk Medium: human review required."},
		{"security downgrade ignored", []taggedFinding{sec}, []validatedIssue{verdict("f0", "valid", "Low")},
			recHuman, "Medium", "Risk Medium: human review required."},
		{"security upgrade counts", []taggedFinding{sec}, []validatedIssue{verdict("f0", "valid", "Critical")},
			recHuman, "High", "Validation: 1 re-graded, risk Medium → High."},
	} {
		st := valStatus(tc.findings...)
		points, ids := slices.Clone(st.Points), listedIDs(st)
		st.Validation = tc.verdicts
		applyValidation(&st, nil)
		if st.Recommendation != tc.rec || st.Risk != tc.risk || st.Rationale[len(st.Rationale)-1] != tc.last {
			t.Errorf("%s: got %s, %s, %q", tc.name, st.Recommendation, st.Risk, st.Rationale)
		}
		if !reflect.DeepEqual(st.Points, points) || !slices.Equal(listedIDs(st), ids) {
			t.Errorf("%s: points %+v, ids %v; want %+v, %v", tc.name, st.Points, listedIDs(st), points, ids)
		}
	}
}

// A group with a security review member is guarded; the group counts as one finding.
func TestApplyValidationSecurityGroup(t *testing.T) {
	st := valStatus(vf("code review", "High", "a.go"), vf("security review", "High", "s.go"))
	st.Groups = []mergeGroup{{Members: []string{"f0", "f1"}, Severity: "High", File: "a.go", Line: 1, Description: "gd",
		Steps: []string{"code review", "security review"}}}
	st.Validation = []validatedIssue{verdict("g0", "invalid", "")}
	applyValidation(&st, nil)
	if st.Risk != "Medium" || st.Rationale[0] != "1 finding at or above the High threshold." {
		t.Errorf("got %s, %q", st.Risk, st.Rationale)
	}
}

// A sensitive area reported by risk assessment is unchanged by validation: with every issue invalid, human review is still required.
func TestApplyValidationSensitiveArea(t *testing.T) {
	areas := []areaEntry{{Area: "authentication", File: "auth.go", Line: 3, Reason: "login"}}
	sensitive := []string{"authentication"}
	findings := []taggedFinding{vf("code review", "High", "a.go"), vf("code review", "Low", "c.go")}
	st := jobStatus{Status: statusDone, HeadSHA: "h", Threshold: "High", SensitiveAreas: sensitive, Findings: findings,
		riskDecision: decideRisk(findings, areas, nil, "High", sensitive)}
	st.Validation = []validatedIssue{verdict("f0", "invalid", ""), verdict("f1", "invalid", "")}
	applyValidation(&st, areas)
	want := []string{"Touches sensitive areas: authentication.", "Risk Medium: human review required.",
		"Validation: 2 issues invalid, risk High → Medium."}
	if st.Recommendation != recHuman || st.Risk != "Medium" || !slices.Equal(st.Rationale, want) {
		t.Errorf("got %s, %s, %q", st.Recommendation, st.Risk, st.Rationale)
	}
}

// approveReasons lists the findings the recomputed decision counts, and confirmReasons cuts exactly those lines.
func TestApproveReasonsValidated(t *testing.T) {
	st := valStatus(vf("code review", "High", "a.go"), vf("code review", "High", "b.go"))
	st.Validation = []validatedIssue{verdict("f0", "invalid", ""), verdict("f1", "valid", "")}
	applyValidation(&st, nil)
	pr := pullRequest{HeadSHA: "h"}
	want := append(append([]string{"Human review required (risk Medium)."}, st.Rationale...), "High code review finding at b.go:1: rewritten f1")
	if got := approveReasons(pr, st, true); !reflect.DeepEqual(got, want) {
		t.Errorf("approveReasons %q\nwant %q", got, want)
	}
	if got := confirmReasons(pr, st, true); len(got) != 0 {
		t.Errorf("confirmReasons %q", got)
	}
	pr.HeadSHA = "h2"
	if got := confirmReasons(pr, st, true); len(got) != 1 {
		t.Errorf("outdated confirmReasons %q", got)
	}
}

// Through the workflow: every issue invalid drops the risk to Low and keeps the points; no validation keeps the decision.
func TestWorkflowValidationRecompute(t *testing.T) {
	invalid := func(items []reconciliationItem) (stepResult, error) {
		res, _ := allValid(items)
		for i := range res.Validation {
			res.Validation[i].Verdict = "invalid"
		}
		return res, nil
	}
	off := runWorkflow(context.Background(), pr(1), valWorkflow(t, false, valCode, valPoints, &valFake{out: allValid}), nil, stackInfo{})
	st := runWorkflow(context.Background(), pr(1), valWorkflow(t, true, valCode, valPoints, &valFake{out: invalid}), nil, stackInfo{})
	if off.Risk != "Medium" || st.Risk != "Low" || st.Recommendation != recAutomated || !reflect.DeepEqual(st.Points, off.Points) ||
		st.Rationale[len(st.Rationale)-1] != "Validation: 2 issues invalid, risk Medium → Low." {
		t.Errorf("off %+v\nvalidated %+v", off.riskDecision, st.riskDecision)
	}
	failed := runWorkflow(context.Background(), pr(1), valWorkflow(t, true, valCode, valPoints, &valFake{out: func(items []reconciliationItem) (stepResult, error) {
		res, _ := invalid(items)
		return stepResult{Validation: res.Validation[:1]}, nil // rejected: an id is missing
	}}), nil, stackInfo{})
	if failed.ValidationNote == "" || !reflect.DeepEqual(failed.riskDecision, off.riskDecision) {
		t.Errorf("failed %+v, note %q", failed.riskDecision, failed.ValidationNote)
	}
	if !reflect.DeepEqual(riskFindings(off), off.Findings) {
		t.Errorf("riskFindings without validation %+v", riskFindings(off))
	}
}
