package main

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"time"
)

const stepTimeout = 10 * time.Minute

const (
	statusQueued   = "queued"
	statusRunning  = "running"
	statusDone     = "done"
	statusFailed   = "failed"
	statusSkipped  = "skipped"   // matches a skip rule; never saved, recomputed on every sync
	statusOnDemand = "on demand" // no saved result and older than maxAge or automatic reviews off; never saved, recomputed on every sync
)

type stepResult struct {
	Summary  string // code review only
	Findings []finding
	Areas    []areaEntry       // risk assessment only
	Points   []pointOfInterest // risk assessment only
	// Reconciliation only: the groups (computed fields set by mergeGroups) and the ungrouped ids.
	Groups    []mergeGroup
	Unchanged []string
	Earlier   []earlierMatch // as parsed
	Resolved  []earlierItem  // set by resolvedEarlier
	// Validation only: the verdicts, checked against the issues.
	Validation []validatedIssue
	// Metrics, also set on error returns.
	Usage            *agentUsage // nil when the agent produced no final report
	ErrorKind        string      // of a failed run; runStep sets errTimeout and errCancelled
	Agent, PromptSHA string      // set by agentStep and the risk step of newWorkflow
	Model            string      // the requested model, stepModel; "" for codex's default
	// Debug only: the Skill calls of a claude stream-json run, which SkillsWatched marks. Never stored.
	Skills        []skillCall
	SkillsWatched bool
}

// taggedFinding is a finding with the step that reported it.
type taggedFinding struct {
	Step string
	finding
	PostedURL string // the PR comment it was posted as, if any
}

// step runs one review step on a PR in ws. It must return promptly once ctx is done.
type step func(ctx context.Context, pr pullRequest, ws workspace) (stepResult, error)

// riskStep is the risk assessment step; it also gets both reviews' findings.
type riskStep func(ctx context.Context, pr pullRequest, ws workspace, findings []taggedFinding) (stepResult, error)

// policyFunc returns the policy a workflow run applies to repo; an error fails the run at the policy phase.
type policyFunc func(ctx context.Context, repo string) (effectivePolicy, error)

type workflow struct {
	policy                     policyFunc
	prepare                    prepareFunc
	codeReview, securityReview step
	architecturalReview        step
	riskAssessment             riskStep
	stepTimeout                time.Duration
	reconciliation             reconciliationStep // nil: not run
	validation                 validationStep     // nil: not run (validate_issues off)
}

// agentRunner is runAgent; tests replace it. areas are the sensitive area names risk assessment may report;
// skillsDir is the config's skills_dir; watchSkills is its show_debug.
type agentRunner func(ctx context.Context, agent, input, dir, tmp, step string, areas []string, skillsDir, model string, watchSkills bool) (stepResult, error)

// logSkills adds the skill lines of res, a run of step on pr, to the debug buffer when its calls were watched.
func logSkills(pr pullRequest, step string, res stepResult) {
	if !res.SkillsWatched {
		return
	}
	prefix := fmt.Sprintf("%s#%d %s: ", pr.Repo, pr.Number, strings.ReplaceAll(step, "-", " "))
	if len(res.Skills) == 0 {
		debugAdd("skill", prefix+"no skill called")
	}
	for _, c := range res.Skills {
		debugAdd("skill", prefix+"skill "+c.Name+" "+c.Outcome)
	}
}

// agentStep is a review step that runs the agent with the prompt pick selects from the run's policy;
// name is the filename-safe step name. docs puts the base branch docs block between the description and the diff.
func agentStep(run agentRunner, pick func(effectivePolicy) stepConfig, name, skillsDir string, watchSkills, docs bool) step {
	return func(ctx context.Context, pr pullRequest, ws workspace) (stepResult, error) {
		sc := pick(ws.Policy)
		desc := ws.Description
		if docs {
			desc += "\n\n" + strings.TrimRight(ws.BaseDocs, "\n")
		}
		res, err := run(ctx, sc.Agent, agentInput(sc.Prompt, pr, pr.HeadSHA, desc, ws.Stack, ws.Diff), ws.Dir, ws.Tmp, name, nil, skillsDir, sc.Model, watchSkills)
		logSkills(pr, name, res)
		return withStepConfig(res, sc), err
	}
}

// withStepConfig returns res with sc's agent and the hash of its resolved prompt.
func withStepConfig(res stepResult, sc stepConfig) stepResult {
	res.Agent, res.PromptSHA = sc.Agent, fmt.Sprintf("%x", sha256.Sum256([]byte(sc.Prompt)))
	res.Model = stepModel(sc.Agent, sc.Model)
	return res
}

// newWorkflow builds the real workflow from cfg; fetch reads a repository's policy file (ghPolicy, or a fake in tests).
func newWorkflow(cfg config, fetch func(ctx context.Context, repo string) (*policy, error), run agentRunner) workflow {
	pol := func(ctx context.Context, repo string) (effectivePolicy, error) {
		p, err := fetch(ctx, repo)
		if err != nil {
			return effectivePolicy{}, err
		}
		return resolvePolicy(p, cfg), nil
	}
	risk := func(ctx context.Context, pr pullRequest, ws workspace, findings []taggedFinding) (stepResult, error) {
		sc := ws.Policy.RiskAssessment
		input := riskInput(sc.Prompt, pr, pr.HeadSHA, ws.Description, ws.Stack, ws.Diff, ws.Policy.Areas, findings)
		res, err := run(ctx, sc.Agent, input, ws.Dir, ws.Tmp, "risk-assessment", areaNames(ws.Policy.Areas), cfg.SkillsDir, sc.Model, cfg.ShowDebug)
		logSkills(pr, "risk-assessment", res)
		return withStepConfig(res, sc), err
	}
	recon := func(ctx context.Context, pr pullRequest, ws workspace, items []reconciliationItem, earlier []earlierItem) (stepResult, error) {
		sc := ws.Policy.Reconciliation
		input := reconciliationInput(sc.Prompt, pr, pr.HeadSHA, ws.Description, ws.Stack, ws.Diff, items, earlier)
		res, err := run(ctx, sc.Agent, input, ws.Dir, ws.Tmp, "reconciliation", nil, cfg.SkillsDir, sc.Model, cfg.ShowDebug)
		logSkills(pr, "reconciliation", res)
		if err == nil {
			res.Groups, err = mergeGroups(items, res)
			if err == nil {
				res.Resolved, err = resolvedEarlier(items, earlier, res.Earlier)
			}
			if err != nil {
				res.Groups, res.Resolved, res.ErrorKind = nil, nil, errBadOutput
			}
		}
		return withStepConfig(res, sc), err
	}
	var valid validationStep // nil when validate_issues is off
	if cfg.ValidateIssues {
		valid = func(ctx context.Context, pr pullRequest, ws workspace, items []reconciliationItem) (stepResult, error) {
			sc := ws.Policy.Validation
			input := validationInput(sc.Prompt, pr, pr.HeadSHA, ws.Description, ws.Stack, ws.Diff, items)
			res, err := run(ctx, sc.Agent, input, ws.Dir, ws.Tmp, "validation", nil, cfg.SkillsDir, sc.Model, cfg.ShowDebug)
			logSkills(pr, "validation", res)
			if err == nil {
				if err = checkValidation(items, res.Validation); err != nil {
					res.Validation, res.ErrorKind = nil, errBadOutput
				}
			}
			return withStepConfig(res, sc), err
		}
	}
	return workflow{pol, ghPrepare,
		agentStep(run, func(p effectivePolicy) stepConfig { return p.CodeReview }, "code-review", cfg.SkillsDir, cfg.ShowDebug, false),
		agentStep(run, func(p effectivePolicy) stepConfig { return p.SecurityReview }, "security-review", cfg.SkillsDir, cfg.ShowDebug, false),
		agentStep(run, func(p effectivePolicy) stepConfig { return p.ArchitecturalReview }, "architectural-review", cfg.SkillsDir, cfg.ShowDebug, true),
		risk, stepTimeout, recon, valid}
}

// runTimed runs f with its own timeout and returns the failure reason, if any.
func runTimed(ctx context.Context, timeout time.Duration, f func(context.Context) error) (reason string, failed bool) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if err := f(ctx); err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return fmt.Sprintf("timed out after %s", timeout), true
		}
		return cutRunes(err.Error(), maxReason), true
	}
	return "", false
}

// runStep runs s, named name, under timeout and returns its result and metrics; a failure has
// status statusFailed or, when ctx was done, statusCancelled, and the reason in Error.
func runStep(ctx context.Context, name string, s step, pr pullRequest, ws workspace, timeout time.Duration) (res stepResult, m stepMetrics) {
	start := time.Now()
	var stepCtx context.Context
	reason, failed := runTimed(ctx, timeout, func(ctx context.Context) (err error) {
		stepCtx = ctx
		res, err = s(ctx, pr, ws)
		return err
	})
	m = stepMetrics{Step: name, Agent: res.Agent, PromptSHA: res.PromptSHA, RequestedModel: res.Model, StartedAt: start.UTC(), FinishedAt: time.Now().UTC(),
		WallMs: time.Since(start).Milliseconds(), Status: statusDone, Usage: res.Usage}
	switch {
	case !failed:
		m.Items = len(res.Findings) + len(res.Areas) + len(res.Points) + len(res.Groups) + len(res.Validation)
		return res, m
	case stepCtx.Err() == context.DeadlineExceeded: // stays set after runTimed's cancel
		m.Status, m.ErrorKind = statusFailed, errTimeout
	case ctx.Err() != nil:
		m.Status, m.ErrorKind = statusCancelled, errCancelled
	default:
		m.Status, m.ErrorKind = statusFailed, cmp.Or(res.ErrorKind, errOther)
	}
	m.Error = reason
	if m.Status == statusFailed {
		fmt.Fprintf(os.Stderr, "%s#%d %s: failed: %s\n", pr.Repo, pr.Number, name, reason)
	}
	return res, m
}

// runWorkflow reads the repository policy, prepares the workspace, runs code, security and architectural review in
// parallel on it, then risk assessment with their findings if all three succeeded. It returns a failed status with the first
// failing step and its reason, or a done status with the findings, the code review's summary, the
// risk decision and the items of earlier, an earlier review's, that it no longer finds. The workspace is removed before it returns.
// stack is pr's place in a stack, zero when it is not in one: the steps then get the `## Stack` block and the lower PRs' diffs.
func runWorkflow(ctx context.Context, pr pullRequest, w workflow, earlier []earlierItem, stack stackInfo) jobStatus {
	m := &reviewMetrics{StartedAt: time.Now().UTC(), Steps: []stepMetrics{}}
	fail := func(step, reason string) jobStatus {
		m.FinishedAt = time.Now().UTC()
		return jobStatus{Status: statusFailed, FailedStep: step, Reason: reason, HeadSHA: pr.HeadSHA, BaseSHA: pr.BaseSHA, BaseRef: pr.BaseRef, Metrics: m}
	}
	// Fetched fresh for every run and kept only for it: a running review keeps the policy it started with.
	var pol effectivePolicy
	if reason, failed := runTimed(ctx, w.stepTimeout, func(ctx context.Context) (err error) {
		pol, err = w.policy(ctx, pr.Repo)
		return err
	}); failed {
		return fail("policy", reason)
	}
	tmp, err := os.MkdirTemp("", "myreview-*")
	if err != nil {
		return fail("prepare", cutRunes(err.Error(), maxReason))
	}
	defer os.RemoveAll(tmp)
	var ws workspace
	if reason, failed := runTimed(ctx, w.stepTimeout, func(ctx context.Context) (err error) {
		if ws, err = w.prepare(ctx, pr, tmp); err != nil {
			return err
		}
		ws.LowerDiffs, err = lowerDiffs(ctx, stack, tmp, ghDiff)
		ws.Stack = stackBlock(stack, tmp, ws.LowerDiffs)
		return err
	}); failed {
		return fail("prepare", reason)
	}
	ws.Policy = pol
	m.DiffFiles, m.DiffBytes = len(changedFiles(ws.Diff)), len(ws.Diff)

	pairCtx, cancelPair := context.WithCancel(ctx)
	defer cancelPair()
	type result struct {
		i   int
		res stepResult
		m   stepMetrics
	}
	var findings []taggedFinding
	var summary, failedStep, reason string
	pair := []string{"code review", "security review", "architectural review"}
	results := make(chan result, len(pair))
	for i, s := range []step{w.codeReview, w.securityReview, w.architecturalReview} {
		go func() {
			res, m := runStep(pairCtx, pair[i], s, pr, ws, w.stepTimeout)
			results <- result{i, res, m}
		}()
	}
	pairMetrics := make([]stepMetrics, len(pair)) // in pair order, whichever ends first
	for range pair {
		// The siblings of the first failure fail with a cancellation error, which is ignored.
		r := <-results
		pairMetrics[r.i] = r.m
		if r.m.Status != statusDone && failedStep == "" {
			failedStep, reason = r.m.Step, r.m.Error
			cancelPair()
		}
		for _, f := range r.res.Findings {
			f.Tags = normTags(r.m.Step, f.Tags)
			findings = append(findings, taggedFinding{Step: r.m.Step, finding: f})
		}
		if r.m.Step == "code review" {
			summary = r.res.Summary
		}
	}
	m.Steps = append(m.Steps, pairMetrics...)
	if failedStep != "" {
		return fail(failedStep, reason)
	}
	// Points in code a lower stack PR added belong to that PR's review: not counted, shown or posted here.
	findings, omitted := dropLower(findings, stack, ws.Diff, ws.LowerDiffs)
	if omitted != "" {
		summary = strings.TrimRight(summary, "\n") + "\n\n" + omitted
	}
	risk := func(ctx context.Context, pr pullRequest, ws workspace) (stepResult, error) {
		return w.riskAssessment(ctx, pr, ws, findings)
	}
	res, rm := runStep(ctx, "risk assessment", risk, pr, ws, w.stepTimeout)
	m.Steps = append(m.Steps, rm)
	if rm.Status != statusDone {
		return fail("risk assessment", rm.Error)
	}
	// Go path matches go first, so an area with paths is touched even if the agent misses it.
	areas := append(pathMatches(pol.Areas, changedFiles(ws.Diff)), res.Areas...)
	names := areaNames(pol.Areas)
	st := jobStatus{Status: statusDone, Summary: summary, Findings: findings, HeadSHA: pr.HeadSHA, BaseSHA: pr.BaseSHA, BaseRef: pr.BaseRef, Metrics: m,
		Threshold: pol.Threshold, ThresholdSource: pol.ThresholdSource, SensitiveAreas: names, AreasSource: pol.AreasSource,
		riskDecision: decideRisk(findings, areas, res.Points, pol.Threshold, names)}
	// Reconciliation runs after the decision and never changes it; its failure leaves the items unmerged and
	// marks nothing resolved. With no current items, every earlier item is resolved without it.
	items := reconciliationItems(st)
	switch {
	case len(items) == 0:
		st.Resolved = earlier
	case w.reconciliation != nil && (len(items) >= 2 || len(earlier) > 0):
		rec := func(ctx context.Context, pr pullRequest, ws workspace) (stepResult, error) {
			return w.reconciliation(ctx, pr, ws, items, earlier)
		}
		res, rm := runStep(ctx, "reconciliation", rec, pr, ws, w.stepTimeout)
		m.Steps = append(m.Steps, rm)
		switch {
		case rm.Status == statusDone:
			st.Groups, st.Resolved = res.Groups, res.Resolved
		case rm.Status == statusCancelled:
			return fail("reconciliation", rm.Error)
		case len(earlier) > 0:
			st.ReconciliationNote = fmt.Sprintf(reconciliationEarlierNote, rm.Error)
		default:
			st.ReconciliationNote = fmt.Sprintf(reconciliationNote, rm.Error)
		}
	}
	// Validation checks the issues (rows with a severity, groups merged) and stores its verdicts next to them;
	// on success the decision is recomputed from them (applyValidation); its failure leaves them unvalidated and the decision as it was.
	if issues := validationItems(st); w.validation != nil && len(issues) > 0 {
		val := func(ctx context.Context, pr pullRequest, ws workspace) (stepResult, error) {
			return w.validation(ctx, pr, ws, issues)
		}
		res, vm := runStep(ctx, "validation", val, pr, ws, w.stepTimeout)
		m.Steps = append(m.Steps, vm)
		switch vm.Status {
		case statusDone:
			st.Validation = res.Validation
			applyValidation(&st, areas)
		case statusCancelled:
			return fail("validation", vm.Error)
		default:
			st.ValidationNote = fmt.Sprintf(validationNote, vm.Error)
		}
	}
	m.FinishedAt = time.Now().UTC()
	return st
}

type jobStatus struct {
	Status, FailedStep, Reason string
	Summary                    string          // the code review's overview of a done workflow
	Findings                   []taggedFinding // of a done workflow
	HeadSHA                    string          // the commit the workflow reviews or reviewed
	// The base commit and branch a done or failed workflow reviewed against, and the number of the open PR whose head
	// was that branch (0: none); all empty in results saved before they existed, which counts as unknown, never as changed.
	BaseSHA, BaseRef string
	BasePR           int
	// The policy a done workflow applied; sources are policySourceRepo or policySourceDefault.
	Threshold, ThresholdSource string
	SensitiveAreas             []string // names
	AreasSource                string
	riskDecision               // of a done workflow
	// Of a done workflow: the reconciliation step's groups, or why it failed.
	Groups             []mergeGroup
	ReconciliationNote string
	// Of a done workflow: the validation step's verdicts (nil when it did not run or failed), or why it failed.
	Validation     []validatedIssue
	ValidationNote string
	// Of a done workflow: the earlier review's items it no longer finds, in snapshot order. Not part of resultID.
	Resolved []earlierItem
	// Outdated is set by the queue: a done or failed result for an older commit than the PR's current head.
	Outdated bool
	// Retargeted is set by the queue: the PR's base branch changed since the result, with the same head, and the old base
	// branch is no longer an open PR's head (the parent merged). The PR needs a rebase, so it is not requeued automatically.
	Retargeted bool
	// last is set by enqueue: the status, recommendation and risk of the PR's last finished (done or failed) result,
	// so a queued or running PR keeps its dashboard place. Unexported, so it is never saved.
	last     *jobStatus
	SkipRule int // the index of the matching skip rule of a skipped PR
	// Metrics of a done or failed workflow; nil for one saved before metrics existed.
	// runWorkflow fills the run, the queue sets RunID, QueuedAt and Attempt.
	Metrics *reviewMetrics
}

type job struct {
	pr pullRequest
	jobStatus
	cancel context.CancelFunc // set while running
	seenAt time.Time          // when the queue first saw pr's head
	// queuedAt is when the job was queued; attempt counts runs of the same head, from 1.
	queuedAt time.Time
	attempt  int
}

// reviewQueue runs at most limit workflows at once, in FIFO order, one live job per PR.
type reviewQueue struct {
	wf           workflow // guarded by mu; setWorkflow replaces it
	limit        int
	store        resultStore
	pending      *pendingStore      // checked marks and drafts; kept across Re-run and new commits, deleted only by prune
	skip         []skipRule         // PRs matching one are not reviewed
	quietPeriod  time.Duration      // how long a ready PR's head must stay unchanged before its outdated result is reviewed again
	maxAge       time.Duration      // PRs with no saved result created longer ago are not queued automatically; 0 means no limit
	now          func() time.Time   // the clock; tests replace it
	record       func(runRecord)    // called once per finished or dropped run, outside mu; nil records nothing
	recordReview func(reviewRecord) // called once per posted (or maybe posted) review; nil records nothing
	chat         *chatManager       // the AI reviewer chat; nil in tests that do not chat
	metrics      *metricsDB         // read by the Statistics page; nil: unavailable

	mu         sync.Mutex
	jobs       map[string]*job // by prKey
	fifo       []string        // keys of queued jobs
	running    int
	parents    map[string]int // by prKey: the number of a stacked PR's parent in the last sync
	autoReview bool           // false: PRs with no saved result are on demand and outdated results are not requeued
	showOwn    bool           // show_own_prs; false: the user's own PRs are treated as if autoReview were off
}

// shortcut: file I/O under the queue lock; files are small and local, move it out if it shows up in latency.
func newReviewQueue(limit int, wf workflow, store resultStore) *reviewQueue {
	return &reviewQueue{wf: wf, limit: limit, store: store, pending: newPendingStore(store), jobs: map[string]*job{}, now: time.Now, autoReview: true}
}

// setAutoReview turns automatic reviews on or off from the next sync; queued and running reviews are kept.
func (q *reviewQueue) setAutoReview(on bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.autoReview = on
}

// setShowOwn sets show_own_prs from the next sync; queued and running reviews are kept.
func (q *reviewQueue) setShowOwn(on bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.showOwn = on
}

// isOwn reports whether pr was opened by login; with login unknown nothing is own.
func isOwn(pr pullRequest, login string) bool {
	return login != "" && strings.EqualFold(pr.Author, login)
}

func prKey(pr pullRequest) string { return fmt.Sprintf("%s#%d", pr.Repo, pr.Number) }

// sync restores or queues PRs it has not seen, in the order given (marking ones older than maxAge with no saved result on demand), follows new commits of known PRs,
// (or all of them when autoReview is off), queues a ready PR's outdated result (only when autoReview is on) once its head has been quiet for quietPeriod,
// marks PRs matching a skip rule as skipped (cancelling their job and deleting their result),
// and cancels and forgets PRs no longer listed. With showOwn off, PRs by login are handled as if autoReview were off.
func (q *reviewQueue) sync(prs []pullRequest, login string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	now := q.now()
	open := make(map[string]bool, len(prs))
	stk := stacks(prs)
	q.parents = map[string]int{}
	heads := map[[2]string]bool{} // repo and head branch of each open PR
	for _, pr := range prs {
		if !pr.CrossRepo {
			heads[[2]string{pr.Repo, pr.HeadRef}] = true
		}
		if s, ok := stk[prKey(pr)]; ok && s.Pos > 1 {
			q.parents[prKey(pr)] = s.Members[s.Pos-2].Number
		}
	}
	for _, pr := range prs {
		k := prKey(pr)
		open[k] = true
		j := q.jobs[k]
		if reason, rule := matchSkip(q.skip, pr); reason != "" {
			if j == nil || j.Status != statusSkipped {
				if j != nil && j.cancel != nil {
					j.cancel() // dispatch drops its result: the job is replaced below
				}
				q.fifo = slices.DeleteFunc(q.fifo, func(s string) bool { return s == k })
				q.store.remove(k)
			}
			q.jobs[k] = &job{pr: pr, jobStatus: jobStatus{Status: statusSkipped, Reason: reason, SkipRule: rule}, seenAt: now}
			continue
		}
		// only a PR with a parent in the stack follows its base; the bottom PR's base is the default branch
		stacked := q.parents[k] > 0
		own := !q.showOwn && isOwn(pr, login)
		switch {
		case j == nil || j.Status == statusSkipped || j.Status == statusOnDemand:
			if st, ok := q.store.load(pr); ok {
				q.jobs[k] = &job{pr: pr, jobStatus: st, seenAt: now}
				if st.Metrics != nil {
					q.jobs[k].attempt = st.Metrics.Attempt // a Re-run after a restart counts on
				}
			} else if own {
				q.jobs[k] = &job{pr: pr, jobStatus: jobStatus{Status: statusOnDemand, Reason: "your own pull request"}, seenAt: now}
			} else if !q.autoReview {
				q.jobs[k] = &job{pr: pr, jobStatus: jobStatus{Status: statusOnDemand, Reason: "automatic reviews are off"}, seenAt: now}
			} else if q.maxAge > 0 && now.Sub(pr.Created) > q.maxAge {
				q.jobs[k] = &job{pr: pr, jobStatus: jobStatus{Status: statusOnDemand, Reason: fmt.Sprintf("created more than %s ago", q.maxAge)}, seenAt: now}
			} else {
				q.enqueue(k, pr)
			}
		case pr.HeadSHA != j.pr.HeadSHA:
			j.seenAt = now
			switch j.Status {
			case statusQueued: // keeps its place in the queue
				j.HeadSHA, j.attempt = pr.HeadSHA, 1
			case statusRunning: // its result is dropped by the q.jobs[key] == j check in dispatch
				j.cancel()
				q.enqueue(k, pr)
			}
		case stacked && pr.BaseSHA != j.pr.BaseSHA && j.Status == statusRunning: // a lower PR changed: review the new base
			j.seenAt = now
			j.cancel()
			q.enqueue(k, pr)
		}
		j = q.jobs[k]
		if stacked && pr.BaseSHA != j.pr.BaseSHA {
			j.seenAt = now // a moved base waits out the quiet period like a push
		}
		j.pr = pr
		j.Outdated = isOutdated(j.jobStatus, pr, stacked)
		j.Retargeted = (j.Status == statusDone || j.Status == statusFailed) && j.HeadSHA == pr.HeadSHA &&
			j.BaseRef != "" && j.BaseRef != pr.BaseRef && !heads[[2]string{pr.Repo, j.BaseRef}]
		if j.Outdated && !j.Retargeted && !pr.Draft && q.autoReview && !own && now.Sub(j.seenAt) >= q.quietPeriod {
			q.enqueue(k, pr)
		}
	}
	for k, j := range q.jobs {
		if open[k] {
			continue
		}
		if j.cancel != nil {
			j.cancel()
		}
		delete(q.jobs, k)
		q.store.remove(k)
		q.fifo = slices.DeleteFunc(q.fifo, func(s string) bool { return s == k })
	}
	q.dispatch()
}

// prune deletes saved results, pending reviews and earlier items snapshots of closed PRs in every repo of repos that s fetched successfully,
// and ends the chat of such a PR.
// It does nothing when s has a global gh error.
func (q *reviewQueue) prune(repos []string, s pollSnapshot) {
	if s.Global != "" {
		return
	}
	open := map[string]bool{}
	for _, pr := range s.PRs {
		open[prKey(pr)] = true
	}
	var pruned []string
	q.mu.Lock()
	for _, repo := range repos {
		if _, failed := s.Errors[repo]; !failed {
			q.store.prune(repo, open) // prune matches only repo's files, so other repos' keys in open are harmless
			q.pending.prune(repo, open)
			q.store.earlierStore().prune(repo, open)
			pruned = append(pruned, repo)
		}
	}
	q.mu.Unlock()
	// outside q.mu: ending the chat waits for its agent to be killed
	q.chat.endIf(func(key string) bool {
		return !open[key] && slices.ContainsFunc(pruned, func(repo string) bool { return strings.HasPrefix(key, repo+"#") })
	})
}

// rerun queues a fresh run of the PR, cancelling a running one; it does nothing for a queued or skipped PR.
// It returns false for an unknown PR.
func (q *reviewQueue) rerun(key string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	j := q.jobs[key]
	if j == nil {
		return false
	}
	if j.Status == statusQueued || j.Status == statusSkipped {
		return true
	}
	if j.cancel != nil {
		j.cancel()
	}
	q.enqueue(key, j.pr)
	q.dispatch()
	return true
}

// shutdown stops starting jobs, cancels the running ones and drops their results, so they are queued
// again on the next start, then waits up to wait for them to end (agents killed, temp dirs removed).
func (q *reviewQueue) shutdown(wait time.Duration) {
	q.mu.Lock()
	q.limit = 0
	for k, j := range q.jobs {
		if j.cancel != nil {
			j.cancel()
			delete(q.jobs, k) // dispatch drops the result of a job no longer in q.jobs
		}
	}
	q.mu.Unlock()
	for deadline := time.Now().Add(wait); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		q.mu.Lock()
		n := q.running
		q.mu.Unlock()
		if n == 0 {
			return
		}
	}
}

// setWorkflow makes the next dispatched jobs use wf; running jobs keep theirs.
func (q *reviewQueue) setWorkflow(wf workflow) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.wf = wf
}

// statuses returns a copy of every job's status by prKey.
func (q *reviewQueue) statuses() map[string]jobStatus {
	q.mu.Lock()
	defer q.mu.Unlock()
	out := make(map[string]jobStatus, len(q.jobs))
	for k, j := range q.jobs {
		out[k] = j.jobStatus
	}
	return out
}

// isOutdated reports whether st, a done or failed result, is out of date for pr: its head moved, or pr is stacked
// and its base moved (a lower PR changed). A non-stacked PR's base (the default branch) moves all the time, so it is not checked.
// An unknown head or stored base never counts as changed.
func isOutdated(st jobStatus, pr pullRequest, stacked bool) bool {
	if st.Status != statusDone && st.Status != statusFailed || pr.HeadSHA == "" {
		return false
	}
	return st.HeadSHA != pr.HeadSHA || stacked && st.BaseSHA != "" && pr.BaseSHA != "" && st.BaseSHA != pr.BaseSHA
}

// RebaseHint is the dashboard and details hint for a Retargeted result; empty otherwise.
func (st jobStatus) RebaseHint() string {
	switch {
	case !st.Retargeted:
		return ""
	case st.BasePR > 0:
		return fmt.Sprintf("Rebase needed: base was retargeted after #%d merged", st.BasePR)
	}
	return "Rebase needed: base was retargeted after its parent merged"
}

// enqueue and dispatch need q.mu held.
func (q *reviewQueue) enqueue(key string, pr pullRequest) {
	attempt := 1
	if prev := q.jobs[key]; prev != nil && prev.HeadSHA == pr.HeadSHA {
		attempt = prev.attempt + 1
	}
	var last *jobStatus
	if prev := q.jobs[key]; prev != nil {
		switch prev.Status {
		case statusDone, statusFailed:
			last = &jobStatus{Status: prev.Status, riskDecision: riskDecision{Recommendation: prev.Recommendation, Risk: prev.Risk}}
		case statusQueued, statusRunning:
			last = prev.last
		}
	}
	now := q.now()
	if prev := q.jobs[key]; prev != nil && prev.Status == statusDone && prev.HeadSHA != pr.HeadSHA {
		q.store.saveEarlier(pr, earlierSnapshot{Repo: pr.Repo, Number: pr.Number, HeadSHA: prev.HeadSHA, Items: earlierItems(prev.jobStatus)})
	}
	q.jobs[key] = &job{pr: pr, jobStatus: jobStatus{Status: statusQueued, HeadSHA: pr.HeadSHA, last: last}, seenAt: now, queuedAt: now, attempt: attempt}
	q.store.remove(key) // a queued or running job has no file, so it is queued again after a restart
	q.fifo = append(q.fifo, key)
}

// maxEarlier caps a snapshot's items; carried resolved items are dropped first.
const maxEarlier = 200

// earlierItems are st's "What to check" rows (groups merged) as earlier items, then st's resolved items.
func earlierItems(st jobStatus) []earlierItem {
	var items []earlierItem
	for _, it := range checkItems(newReport("", 0, st), st, pendingPR{}) {
		step := cmp.Or(it.Finding.Step, "risk assessment")
		if it.Group != nil {
			step = strings.Join(it.Group.Steps, ", ")
		}
		items = append(items, earlierItem{ID: it.ID, Commit: st.HeadSHA, Step: step, Severity: it.Finding.Severity,
			File: it.File, Line: it.Line, Title: it.Title, Text: it.Text})
	}
	items = append(items, st.Resolved...)
	return items[:min(len(items), maxEarlier)]
}

func (q *reviewQueue) dispatch() {
	for q.running < q.limit && len(q.fifo) > 0 {
		key := q.fifo[0]
		q.fifo = q.fifo[1:]
		j := q.jobs[key]
		ctx, cancel := context.WithCancel(context.Background())
		j.Status, j.cancel = statusRunning, cancel
		q.running++
		pr, wf := j.pr, q.wf // sync replaces j.pr and setWorkflow q.wf under the lock; a running job keeps its workflow
		// basePR is read with pr, so a saved parent number matches the saved base branch
		runID, queuedAt, attempt, basePR := rand.Text(), j.queuedAt.UTC(), j.attempt, q.parents[key]
		earlier := q.store.loadEarlier(pr, pr.HeadSHA)
		open := make([]pullRequest, 0, len(q.jobs))
		for _, oj := range q.jobs {
			open = append(open, oj.pr)
		}
		stack := stacks(open)[key]
		go func() {
			st := runWorkflow(ctx, pr, wf, earlier, stack)
			cancel()
			st.Metrics.RunID, st.Metrics.QueuedAt, st.Metrics.Attempt = runID, queuedAt, attempt
			outcome := statusCancelled
			q.mu.Lock()
			if q.jobs[key] == j { // a cancelled or replaced job's result is dropped
				j.cancel = nil
				j.jobStatus = st
				j.BasePR = basePR
				q.store.save(pr, j.jobStatus)
				outcome = st.Status
			}
			record := q.record
			q.mu.Unlock()
			if record != nil {
				record(runRecord{PR: pr, Status: st, Outcome: outcome})
			}
			q.mu.Lock()
			q.running-- // only after record, so shutdown waits until the record is queued before metrics.db closes
			q.dispatch()
			q.mu.Unlock()
		}()
	}
}
