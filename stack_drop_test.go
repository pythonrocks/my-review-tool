package main

import (
	"strings"
	"testing"
)

const (
	// #7 adds w.py (5 lines); #8 adds a line to README.md; #9 adds linestat.py.
	diff7 = "diff --git a/w.py b/w.py\nnew file mode 100644\n--- /dev/null\n+++ b/w.py\n@@ -0,0 +1,5 @@\n+a\n+b\n+c\n+d\n+e\n"
	diff8 = "diff --git a/README.md b/README.md\n--- a/README.md\n+++ b/README.md\n@@ -1,2 +1,3 @@\n x\n+y\n z\n"
	diff9 = "diff --git a/linestat.py b/linestat.py\nnew file mode 100644\n--- /dev/null\n+++ b/linestat.py\n@@ -0,0 +1 @@\n+l\n"
	// #10 inserts 2 lines at the top of w.py, so its line 3 is #7's line 1.
	diff10 = "diff --git a/w.py b/w.py\n--- a/w.py\n+++ b/w.py\n@@ -0,0 +1,2 @@\n+n1\n+n2\n"
)

func tf(file string, line int) taggedFinding {
	return taggedFinding{Step: "code review", finding: finding{File: file, Line: line, Title: file}}
}

func titles(fs []taggedFinding) string {
	var out []string
	for _, f := range fs {
		out = append(out, f.Title)
	}
	return strings.Join(out, ",")
}

func TestDropLower(t *testing.T) {
	lower := map[int]string{7: diff7, 8: diff8, 9: diff9}
	own := unifiedDiff(diff10)
	in := []taggedFinding{
		tf("w.py", 3),      // outside #10's diff, #7 added it: dropped
		tf("w.py", 1),      // #10's own line: kept
		tf("other.py", 4),  // in no diff: kept, outside diff
		tf("README.md", 2), // #8 added it: dropped
		tf("README.md", 1), // context in #8, not added: kept
	}
	kept, line := dropLower(in, stack4(4), diff10, lower)
	if titles(kept) != "w.py,other.py,README.md" || line != "2 points in code from lower PRs (#7, #8) omitted" {
		t.Fatalf("kept %q, line %q", titles(kept), line)
	}
	if !outsideDiff(own, "other.py", 4) || outsideDiff(own, "w.py", 1) {
		t.Error("outside-diff marker of the kept points")
	}

	one, line := dropLower(in[:3], stack4(4), diff10, lower)
	if len(one) != 2 || line != "1 point in code from lower PRs (#7) omitted" {
		t.Errorf("one: %q %q", titles(one), line)
	}

	// nothing dropped: no line, findings unchanged
	if got, line := dropLower(in[1:3], stack4(4), diff10, lower); len(got) != 2 || line != "" {
		t.Errorf("none dropped: %q %q", titles(got), line)
	}
	// a non-stacked PR or the bottom PR keeps everything
	for _, s := range []stackInfo{{}, stack4(1)} {
		if got, line := dropLower(in, s, diff10, lower); len(got) != len(in) || line != "" {
			t.Errorf("pos %d: %q %q", s.Pos, titles(got), line)
		}
	}
	// a missing lower diff, above or at the owner, keeps the point (fail open)
	for _, miss := range []int{9, 7} {
		l := map[int]string{7: diff7, 8: diff8, 9: diff9}
		delete(l, miss)
		if got, _ := dropLower(in[:1], stack4(4), diff10, l); len(got) != 1 {
			t.Errorf("without #%d: dropped", miss)
		}
	}
	// a lower diff cut before the file keeps the point; one listing other files is passed through
	cut := map[int]string{7: diff7, 8: diff8, 9: diff9 + "\n" + diffCutMarker + "\n"}
	if got, _ := dropLower(in[:1], stack4(4), diff10, cut); len(got) != 1 {
		t.Error("cut lower diff: dropped")
	}
	// a lower diff cut mid-hunk of the file keeps the point
	mid := map[int]string{7: diff7[:len(diff7)-6] + "\n" + diffCutMarker + "\n", 8: diff8, 9: diff9}
	if got, _ := dropLower(in[:1], stack4(4), diff10, mid); len(got) != 1 {
		t.Error("lower diff cut mid-hunk: dropped")
	}
}

func TestDropLowerNotPosted(t *testing.T) {
	kept, _ := dropLower([]taggedFinding{tf("w.py", 3), tf("other.py", 4)}, stack4(4), diff10, map[int]string{7: diff7, 8: diff8, 9: diff9})
	var drafts []pendingDraft
	for _, f := range kept {
		drafts = append(drafts, pendingDraft{File: f.File, Line: f.Line, Text: "about " + f.File})
	}
	rv := newReview("c", "COMMENT", "Summary", drafts).splitOutside(unifiedDiff(diff10))
	if strings.Contains(rv.Body, "w.py") || !strings.Contains(rv.Body, "`other.py:4`") || len(rv.Comments) != 0 {
		t.Errorf("body %q, %d inline", rv.Body, len(rv.Comments))
	}
}

func TestUnifiedDiff(t *testing.T) {
	d := unifiedDiff(diff7 + diff8 + "diff --git a/gone.py b/gone.py\ndeleted file mode 100644\n--- a/gone.py\n+++ /dev/null\n@@ -1 +0,0 @@\n-x\n")
	if len(d.Files) != 2 || d.Truncated || d.Files[1].Filename != "README.md" || len(d.Files[0].Hunks) != 1 || len(d.Files[1].Hunks[0].Lines) != 3 {
		t.Fatalf("%+v", d)
	}
	if baseLine(d.Files[1], 3) != 2 || baseLine(d.Files[1], 2) != 0 || baseLine(d.Files[1], 9) != 8 || baseLine(d.Files[0], 4) != 0 {
		t.Error("baseLine")
	}
}
