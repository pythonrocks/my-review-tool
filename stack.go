package main

import (
	"cmp"
	"slices"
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
