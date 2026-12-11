package main

import (
	"cmp"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// stackInfo is a PR's place in a stack of PRs: a PR's parent is the open PR in the same repository whose head branch is its base branch.
// Members is the PR's chain, bottom first, and Pos its 1-based position in Members.
type stackInfo struct {
	Members []pullRequest
	Pos     int
	Root    string // prKey of the stack's bottom PR; every chain of a fork shares it
}

// stacks maps the prKey of each stacked PR in prs to its stackInfo; a PR with no parent and no child is left out.
// At a fork each child starts its own chain under the shared parent; the parent takes the chain of its lowest-numbered child.
// A cycle is cut at its lowest-numbered PR. A cross-repository PR is never a parent: its head branch lives in the fork.
func stacks(prs []pullRequest) map[string]stackInfo {
	type branch struct{ repo, name string }
	byHead := map[branch]int{}
	for i, pr := range prs {
		if pr.HeadRef == "" || pr.CrossRepo {
			continue
		}
		b := branch{pr.Repo, pr.HeadRef}
		if _, dup := byHead[b]; dup {
			byHead[b] = -1 // ambiguous, link neither
		} else {
			byHead[b] = i
		}
	}
	parent := make([]int, len(prs))
	for i, pr := range prs {
		parent[i] = -1
		if j, ok := byHead[branch{pr.Repo, pr.BaseRef}]; ok && pr.BaseRef != "" && j != i {
			parent[i] = j
		}
	}
	// cut each cycle at its lowest-numbered member, so every PR hangs below exactly one root
	for i := range prs {
		seen := map[int]bool{}
		j := i
		for j >= 0 && !seen[j] {
			seen[j] = true
			j = parent[j]
		}
		if j < 0 {
			continue
		}
		low := j
		for k := parent[j]; k != j; k = parent[k] {
			if prs[k].Number < prs[low].Number {
				low = k
			}
		}
		parent[low] = -1
	}
	children := make([][]int, len(prs))
	for i, p := range parent {
		if p >= 0 {
			children[p] = append(children[p], i)
		}
	}
	for _, c := range children {
		slices.SortFunc(c, func(a, b int) int { return cmp.Compare(prs[a].Number, prs[b].Number) })
	}
	out := map[string]stackInfo{}
	var walk func(root string, path []int)
	walk = func(root string, path []int) {
		last := path[len(path)-1]
		if len(children[last]) > 0 {
			for _, c := range children[last] {
				walk(root, append(slices.Clip(path), c))
			}
			return
		}
		if len(path) < 2 {
			return
		}
		members := make([]pullRequest, len(path))
		for k, i := range path {
			members[k] = prs[i]
		}
		for k, i := range path {
			if _, done := out[prKey(prs[i])]; !done { // a fork's parent keeps its first chain
				out[prKey(prs[i])] = stackInfo{Members: members, Pos: k + 1, Root: root}
			}
		}
	}
	for i, p := range parent {
		if p < 0 {
			walk(prKey(prs[i]), []int{i})
		}
	}
	return out
}

// groupStacks reorders sorted prs so each stack's PRs follow each other in stack order, bottom first,
// at the place of the stack's first PR in prs. A fork's chains follow each other under their shared parent.
func groupStacks(prs []pullRequest, st map[string]stackInfo) []pullRequest {
	out := make([]pullRequest, 0, len(prs))
	placed := map[string]bool{}
	for _, pr := range prs {
		s, ok := st[prKey(pr)]
		if !ok {
			out = append(out, pr)
			continue
		}
		if placed[s.Root] {
			continue
		}
		placed[s.Root] = true
		seen := map[string]bool{}
		for _, m := range prs { // every chain of this root, in member order
			ms, ok := st[prKey(m)]
			if !ok || ms.Root != s.Root {
				continue
			}
			for _, x := range ms.Members {
				if !seen[prKey(x)] {
					seen[prKey(x)] = true
					out = append(out, x)
				}
			}
		}
	}
	return out
}

// lowerDiffs fetches the diff of each member below s.Pos with diff and writes it to <tmp>/stack/<number>.diff,
// cut at maxDiff. It returns the written diffs by PR number. A failed fetch is logged and left out: it never fails the review.
func lowerDiffs(ctx context.Context, s stackInfo, tmp string, diff func(ctx context.Context, repo string, number int) ([]byte, error)) (map[int]string, error) {
	if s.Pos < 2 {
		return nil, nil
	}
	dir := filepath.Join(tmp, "stack")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	out := map[int]string{}
	for _, m := range s.Members[:s.Pos-1] {
		d, err := diff(ctx, m.Repo, m.Number)
		if err != nil {
			fmt.Fprintf(os.Stderr, "%s#%d: diff of lower stack PR #%d unavailable: %v\n", m.Repo, s.Members[s.Pos-1].Number, m.Number, err)
			continue
		}
		if len(d) > maxDiff {
			d = append(d[:maxDiff:maxDiff], "\n"+diffCutMarker+"\n"...)
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("%d.diff", m.Number)), d, 0o600); err != nil {
			return nil, err
		}
		out[m.Number] = string(d)
	}
	return out, nil
}

// stackBlock is the `## Stack` block of the agent input for a PR at s, with the lower diffs lowerDiffs wrote under tmp;
// "" when the PR is not in a stack.
func stackBlock(s stackInfo, tmp string, diffs map[int]string) string {
	if s.Pos == 0 {
		return ""
	}
	pr := s.Members[s.Pos-1]
	var b strings.Builder
	fmt.Fprintf(&b, "## Stack\nThis PR is #%d, position %d of %d in a stack.", pr.Number, s.Pos, len(s.Members))
	if s.Pos > 1 {
		fmt.Fprintf(&b, " Its base branch is the head branch of #%d.", s.Members[s.Pos-2].Number)
	}
	b.WriteString("\nMembers, bottom first:\n")
	for i, m := range s.Members {
		fmt.Fprintf(&b, "- #%d %s", m.Number, m.Title)
		if i == s.Pos-1 {
			b.WriteString(" (this PR)")
		}
		b.WriteString("\n")
	}
	b.WriteString("Review only this PR's changes, its diff. Code from lower PRs is context, not under review: " +
		"do not report problems in lines that only lower PRs changed.\n")
	if s.Pos > 1 {
		b.WriteString("The lower PRs' diffs, to tell their changes from this PR's:\n")
		for _, m := range s.Members[:s.Pos-1] {
			if _, ok := diffs[m.Number]; ok {
				fmt.Fprintf(&b, "- #%d: %s\n", m.Number, filepath.Join(tmp, "stack", fmt.Sprintf("%d.diff", m.Number)))
			} else {
				fmt.Fprintf(&b, "- #%d: unavailable\n", m.Number)
			}
		}
	}
	return b.String()
}

// unifiedDiff parses a unified diff (gh pr diff) into a prDiff, with each file's hunks from parsePatch. A deleted file
// is left out; a file whose hunks do not parse (a diff cut mid-hunk, a binary file) has none. Truncated means the diff
// was cut at maxDiff, so a file missing from it is unknown.
func unifiedDiff(s string) prDiff {
	d := prDiff{Truncated: strings.Contains(s, "\n"+diffCutMarker+"\n")}
	for _, sec := range strings.Split("\n"+s, "\ndiff --git ")[1:] {
		head, patch, _ := strings.Cut(sec, "\n@@")
		var name string
		for _, l := range strings.Split(head, "\n") {
			if n, ok := strings.CutPrefix(l, "+++ "); ok {
				n = strings.TrimSuffix(n, "\t")
				if u, err := strconv.Unquote(n); err == nil {
					n = u
				}
				name, _ = strings.CutPrefix(n, "b/")
			}
		}
		if name == "" || name == "/dev/null" {
			continue
		}
		f := diffFile{prFile: prFile{Filename: name}}
		f.Hunks, _ = parsePatch("@@" + strings.TrimSuffix(patch, "\n"+diffCutMarker+"\n"))
		d.Files = append(d.Files, f)
	}
	return d
}

// baseLine maps new-side line n of f to its old-side line; 0 when this diff added the line.
func baseLine(f diffFile, n int) int {
	shift := 0
	for _, h := range f.Hunks {
		if n < h.newFirst() {
			break
		}
		if n <= h.newEnd() {
			for _, l := range h.Lines {
				if l.New == n {
					return l.Old // 0 for an added line
				}
			}
		}
		shift += h.NewCount - h.OldCount
	}
	return n - shift
}

// lowerOwner is the number of the lower member of s whose diff added file:line, a line outside own, this PR's diff;
// 0 when none did or it cannot be told. The line is followed down the stack, through each lower diff to its base.
// A lower diff that is missing, or cut before the file, or whose file has no parsed hunks, stops the search (fail open).
// shortcut: a file renamed in a lower PR is not followed to its old name, follow PreviousFilename if that misses repeats.
func lowerOwner(own prDiff, lower map[int]prDiff, s stackInfo, file string, line int) int {
	if s.Pos < 2 || line < 1 || !outsideDiff(own, file, line) {
		return 0
	}
	n := line
	if i := slices.IndexFunc(own.Files, func(f diffFile) bool { return f.Filename == file }); i >= 0 {
		n = baseLine(own.Files[i], n)
	}
	for k := s.Pos - 2; k >= 0; k-- {
		d, ok := lower[s.Members[k].Number]
		if !ok {
			return 0
		}
		i := slices.IndexFunc(d.Files, func(f diffFile) bool { return f.Filename == file })
		if i < 0 {
			if d.Truncated {
				return 0
			}
			continue
		}
		if len(d.Files[i].Hunks) == 0 {
			return 0
		}
		if n = baseLine(d.Files[i], n); n == 0 {
			return s.Members[k].Number
		}
	}
	return 0
}

// dropLower drops the findings in code a lower member of s added (lowerOwner), given this PR's diff and the lower
// diffs by PR number, and returns the kept findings and the summary line for the dropped ones ("" when none).
func dropLower(findings []taggedFinding, s stackInfo, diff string, lowerDiffs map[int]string) ([]taggedFinding, string) {
	if s.Pos < 2 {
		return findings, ""
	}
	own := unifiedDiff(diff)
	lower := map[int]prDiff{}
	for n, d := range lowerDiffs {
		lower[n] = unifiedDiff(d)
	}
	var kept []taggedFinding
	var owners []int
	dropped := 0
	for _, f := range findings {
		if o := lowerOwner(own, lower, s, f.File, f.Line); o != 0 {
			dropped++
			if !slices.Contains(owners, o) {
				owners = append(owners, o)
			}
			continue
		}
		kept = append(kept, f)
	}
	if dropped == 0 {
		return findings, ""
	}
	slices.Sort(owners)
	refs := make([]string, len(owners))
	for i, o := range owners {
		refs[i] = fmt.Sprintf("#%d", o)
	}
	return kept, fmt.Sprintf("%s in code from lower PRs (%s) omitted", plural(dropped, "point"), strings.Join(refs, ", "))
}
