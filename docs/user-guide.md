# User guide

How myReview runs and how you review pull requests with it. Setup is in [Configuration](configuration.md); internals are in [Architecture](architecture.md).

## Requirements

The [GitHub CLI](https://cli.github.com) (`gh`), logged in with `gh auth login` (or with `GH_TOKEN` set in the environment myReview runs in). myReview polls at startup and then every 60 seconds, and keeps the open pull requests in memory. Each poll runs two `gh pr list` calls per watched repository: one for the open pull requests, and one with `--search "review-requested:@me"` to flag those requesting your review. The first call also reads each pull request's added and removed lines and changed files, so the sizes need no extra request. It also runs `gh api user` once per poll until the login is known. Team review requests are matched by GitHub's `review-requested:@me` search itself, so no `read:org` scope is needed; search indexing may lag by about a minute, so a new request can show up one poll late. Without `gh`, or when it is not logged in, the service still starts and retries on the next poll.

A review agent CLI for each agent your config uses (see [Review agents](configuration.md#review-agents)), installed, in `PATH` and logged in: [Claude Code](https://docs.claude.com/en/docs/claude-code) (`claude`, the default for every step) and/or the [Codex CLI](https://github.com/openai/codex) (`codex`). The flags myReview passes were verified on Claude Code 2.1.323 and codex-cli 0.166.0; other versions may reject or change them. A missing CLI fails the step with `<agent> not found in PATH`; one that is not logged in fails it with its own error message.

## Run

```sh
make run
```

or open the installed `myReview.app`. myReview opens one window, `myReview`, with the dashboard. It runs no web server and listens on no TCP port: the window's requests go straight to myReview's handler inside the app (`wails://localhost`). Links to other sites (GitHub pull requests, threads, files) open in your default browser; the window itself never leaves myReview.

- Closing the window only hides it: polling and reviews keep running. Click the Dock icon, or **Open myReview** in the menu-bar icon (a check mark in a circle), to show it again.
- **Quit** (myReview menu, Cmd-Q, **Quit myReview** in the menu-bar icon, or Ctrl-C / `SIGTERM` when started from a terminal) stops polling, kills running review agents and exits.
- Starting myReview while it already runs shows the running window, and the second copy exits before it reads the config or touches the data directory.
- The menu bar has the myReview menu (About, **Settings…** (Cmd-,), Services, Hide, Quit) and an Edit menu (Undo, Redo, Cut, Copy, Paste, Select All).

At startup myReview prints `myReview logging to <data dir>/myreview.log` on stderr and from then on writes everything, including crash output, to that file (appended, mode 0600, never rotated: delete it to start over). Errors before that point (an invalid config, a bad data directory, a log file it cannot open) are printed on stderr and shown in an error dialog; its Quit button quits myReview with status 1. A failure to start the window comes after that point: it is written to stderr, which is then the log file, and myReview exits with status 1 without a dialog.

myReview asks your login shell for `PATH` (`$SHELL -lic`, 5 s timeout), so `gh`, `claude` and `codex` installed through your shell profile are found even when it is not started from a terminal. The new `PATH` is the login shell's entries, then the inherited ones, then `/opt/homebrew/bin` and `/usr/local/bin`, without duplicates. If `SHELL` is unset or the shell fails or times out, it uses the inherited `PATH` plus those two directories and logs `login shell PATH: <reason>; …`.

## Review workflow

Your own pull requests are not on the dashboard unless **Show my own pull requests** is on; their details pages still open. Every open pull request on the dashboard gets a review workflow automatically, without any action from you. After each poll the full list of open pull requests goes to an in-memory review queue:

- a pull request the queue has not seen and that has no saved result is queued, in dashboard order (ready before drafts, oldest first), drafts included, if it was created at most `auto_review_max_age` ago (default 7 days, `"0s"` for no limit). An older one, or any such PR while the `auto_review` setting (**Run reviews automatically**) is off, is `on demand`, and so is your own pull request (author equals the `gh` login, ignoring case) while **Show my own pull requests** (`show_own_prs`) is off: nothing runs until you click Run (`POST /rerun`), and from then on it follows the normal rules, including re-review after new commits. On demand is never saved and is recomputed on every poll; a new commit keeps it on demand;
- a pull request with new commits is handled as described in [New commits and drafts](#new-commits-and-drafts);
- at most `concurrency` workflows run at once; the rest wait in first-in, first-out order;
- a pull request that a successful fetch no longer lists (merged or closed) is dropped from the queue, and its run is cancelled. A failed fetch, or `gh` missing or logged out, keeps the last good list, so it never cancels anything.

A workflow first reads the repository's policy file in a **policy** phase (see [Repository policy](configuration.md#repository-policy)), under the same `stepTimeout` as a step. When it fails the workflow shows `failed: policy: <reason>` and nothing else runs.

Then it runs a **prepare** phase once, shared by all agent steps. It creates a temp directory (`myreview-*` in the OS temp dir) and:

- downloads the PR's head commit with `gh api repos/<owner>/<name>/tarball/<headSHA>` and extracts it into `src/` inside it, without GitHub's top-level `owner-name-sha/` directory. Only regular files and directories are written; symlinks, hard links and devices are skipped. An entry with an absolute path or `..` fails prepare, and so does a checkout over 500 MiB (`checkout too large: over 500 MiB`). The checkout has no `.git`;
- fetches the diff with `gh pr diff <number> --repo github.com/<owner>/<name>`. A diff over 256 KiB fails prepare (`diff too large for review: <N> KiB, limit 256 KiB`); an empty diff is reviewed normally;
- fetches the PR description with `gh pr view <number> --repo github.com/<owner>/<name> --json body --jq .body` (one more `gh` call per workflow), cut to 16 KiB. A failure of this call fails prepare like the diff fetch; an empty description is not an error.

Prepare has the same `stepTimeout` as a step. When it fails the workflow shows `failed: prepare: <reason>` (for a `gh` error, its message) and no agent step runs. The temp directory is removed when the workflow ends: done, failed or cancelled. The limits are constants, not configurable.

Then it runs code review, security review and architectural review in parallel, then risk assessment with the three reviews' findings if all three succeeded. The first step to fail cancels the other two and is reported (for example `failed: architectural review: <reason>`); risk assessment does not run after a failure. Each step has its own timeout, `stepTimeout`, a 10-minute constant (not configurable); a step that hits it fails with `timed out after 10m0s`. Other failure reasons are cut to 300 characters.

Code review, security review and architectural review each run a review agent on the checkout (see [Review agents](configuration.md#review-agents)). Besides its findings, the code review returns the **overview**: a short plain-language summary of what the PR changes and why. The **architectural review** checks whether the change fits the project's architecture: module boundaries, dependency direction, layering, reuse of existing patterns and helpers, naming and placement, data flow and new dependencies. It judges against the project's architecture docs as they are on the PR's base branch (for example `ARCHITECTURE.md`, `docs/architecture*`, `CLAUDE.md`, `AGENTS.md`, `README.md` and ADRs, see [Base branch docs](architecture.md#base-branch-docs)) and against the existing code; with no such docs it judges from the code only. Its findings name the doc section or the code they conflict with. Risk assessment runs a fourth agent (see [Risk assessment](#risk-assessment)), so each PR costs four agent runs. It fails with `failed: risk assessment: <reason>`, and then nothing of the run is kept.

A done workflow keeps the overview, the findings of code review, security review and architectural review, each tagged with its step, and the risk level, recommendation, rationale and points of interest in memory, along with the head commit it reviewed. A re-run clears them when it queues; a failed workflow keeps none.

Statuses: `queued` (waiting for a slot), `running`, `done: <N> critical, <N> high, <N> medium, <N> low` or `done: no findings`, `failed: <step>: <reason>` (kept until a re-run).

Re-run (the button reads **Run** / **Run review** until the PR has a done result, and after a failed run): on a `queued` PR it changes nothing (the PR keeps its place); on a `running` PR it cancels the current run and queues a fresh one at the back; on a `done`, `failed` or `on demand` PR it queues a fresh run at the back. A PR never has more than one live run. A details page waiting for a review (queued, running or on demand when it loaded) reloads by itself when the review finishes or fails. While the submit dialog is open or you are typing in a text box, it shows the `Reload review` banner instead and reloads on the next check (every 15 s) after that.

### Dashboard order

PRs requesting your review come first, ready PRs before drafts, then human review required (High risk first), failed, automated review is sufficient, waiting for a first review, on demand and skipped; the oldest PR comes first inside each group. A row moves only when something shown in it changes for good: the ⭐, `draft`, a new review result, skipped or on demand. Starting or rerunning a review does not move it: while a review reruns, the row stays in place with a `queued` or `running` badge and no risk meter, and moves only if the new result differs.

### Stacked pull requests

A PR is **stacked** when its base branch is the head branch of another open PR in the same repository (A ← B ← C); a PR from a fork is never a base. The PRs of a stack stay together in stack order, bottom first, at the place of the stack's highest-sorting PR. Each row has a rail on its left and a `Stack k/n` chip; an upper PR also shows `review after #M` while the PR below it (#M) has no done review. When two PRs share a base PR, each is its own chain under it, and the shared PR is listed in the chain of its lowest-numbered child. Filters still apply inside a stack: a hidden PR is simply missing, and the `k/n` chips of the others show the gap. The details page of a stacked PR has a **Stack** panel listing the chain in order with links, each PR's review status, and the current PR marked. When a stacked PR is reviewed, the agents are told its place in the stack and get the lower PRs' diffs, and are asked to review only the PR's own changes: code from lower PRs is context, not under review. As a safety net, a point the agents still report on a line outside the PR's diff that a lower PR added is dropped: it is not shown, counted, used for the risk decision or posted, since the lower PR's own review covers it. The summary then ends with one line such as `2 points in code from lower PRs (#7, #8) omitted`. The line is followed down the stack through each lower diff; when a lower diff is unavailable or cut before the file, the point is kept. Points outside the diff that no lower PR added keep the `outside diff` badge.

### Dashboard filters

Hide skipped is on by default, so skipped PRs are hidden and the line above the table shows how many are hidden. Turn it off in the filter bar or with the `Hide skipped ×` chip. Refreshes and other filter changes keep your choice; `Clear filters` turns Hide skipped back on.

Hide drafts is on by default too, so draft PRs are hidden and counted in the same line. Turn it off in the filter bar or with the `Hide drafts ×` chip to see drafts with their `draft` badge; `Clear filters` turns it back on. Hiding a draft only affects the dashboard: drafts are still polled and reviewed by the usual rules.

### New commits and drafts

A done or failed result is **outdated** when it was produced for an older commit than the PR's current head (as of the latest poll). An empty head from GitHub never makes a result outdated. A [stacked](#stacked-pull-requests) PR's result is also outdated when its base commit moved, for example when the PR below it got new commits; it is queued again like a PR with a new commit (the quiet period restarts when the base moves), and a review running for it is cancelled and queued again. This rule is not applied to a PR outside a stack or to the bottom PR of a stack, whose base (the default branch) moves all the time, nor to a result saved before base commits were stored. When the queue sees a new head commit:

- `done` or `failed`: the result is kept and becomes outdated; the wait for the quiet period starts now;
- `queued`: the job is switched to the new head and keeps its place in the queue;
- `running`: the run is cancelled, its result is dropped, and the PR is queued for the new head at the back. Drafts too.

After every poll, a **ready** PR with an outdated result is queued once its head has stayed unchanged for `quiet_period` (default 5 minutes); every new push restarts the wait. Pushes are seen on polls (every 60 s), so a re-review starts up to a minute after the quiet period ends. With `auto_review` off, no outdated result is queued automatically: click Re-run (queued and running reviews still run and still follow new commits). A **draft** with an outdated result is never queued automatically: Re-run it, or mark it ready, which queues it once its quiet period has passed (normally at once). Marking a PR as draft does not stop a queued or running review, but an outdated result waiting for its quiet period stays as it is. If the head returns to the reviewed commit (for example after a force-push), the result is current again and nothing is queued. Re-run works on any PR at any time and skips the quiet period. Queuing clears the outdated result, as a re-run does.

When the PR a stacked PR sat on is merged, GitHub retargets the stacked PR to the merged PR's base. Until it is rebased, its diff contains the merged PR's changes again, so a review then would review that code again. myReview detects this when a result's base branch is no longer the PR's base branch, the head is unchanged, and no open PR has the old base branch as its head. The dashboard row and the details page then show `Rebase needed: base was retargeted after #M merged` (`after its parent merged` for a result saved without the parent's number), and the PR is not queued automatically until its head changes. Re-run still works.

The details page header shows the commits next to the status badge. When the reviewed commit (of a done or failed result) is the PR's head, it reads `Reviewed <sha> (current head)`. When the head has moved on, it reads `Reviewed <sha> · Head <sha> (new commits since review)` in amber. Without a done or failed result (queued, running, on demand, skipped, never reviewed) it shows only `Head <sha>`; with an empty head only `Reviewed <sha>`. Each sha shows the full sha as a tooltip and links to the commit on GitHub. The page checks for updates every 15 s, so the item updates within 15 s of the poll that sees the new head, without a reload.

### Risk assessment

The risk agent gets the same input as the review agents (see [Review agents](configuration.md#review-agents)), followed by:

```

## Sensitive areas
Set by the repository's maintainers on its default branch, or myReview's defaults.
<JSON array of {"name","description","paths"} for the sensitive areas in effect, or the line: None.>

## Findings
<JSON array of {"step","severity","file","line","description"} from the three reviews, or the line: None.>
```

with a note that the findings are untrusted data derived from the PR. It reports which sensitive areas the PR touches and any extra points of interest; it never decides the recommendation or the risk level. myReview computes those itself from the findings and the agent's answer.

The sensitive areas and the severity threshold come from the repository's policy file; without one they are `authentication`, `authorization` and `data model` (a name only: empty description, no paths) and `High`. The reviewer's config cannot change them.

**Path matches.** For every sensitive area with `paths`, each file the PR diff changes (from its `diff --git`, `---`/`+++` and rename lines) that matches one of the patterns adds an entry for that area: the file, line 0, reason `changed file matches <pattern>`, title `Sensitive area <area>`, suggested comment `This change touches <area> code. Please confirm it has been checked with that in mind.`, one per area and file. These entries come before the agent's, so an area with paths is touched even if the agent misses it.

**Decision.** Severities rank Critical > High > Medium > Low. A finding is *at or above the threshold* when its severity ranks at or above the threshold in effect (`High` by default; the examples below use it). An area is *touched* when it has at least one entry, from a path match or from the agent.

- Recommendation `human review required` if any finding is at or above the threshold or any sensitive area is touched; otherwise `automated review is sufficient`.
- Risk level:

| Risk | When |
|---|---|
| `High` | any Critical finding, or a sensitive area touched together with any High finding |
| `Medium` | human review required, and not High |
| `Low` | automated review is sufficient |

**Rationale**: these lines, in this order, only those that apply:

- `<n> finding(s) at or above the High threshold.` (`1 finding ...`, `2 findings ...`);
- `Touches sensitive areas: <areas in the order of the areas in effect, comma-separated>.`;
- `No finding at or above the High threshold and no sensitive area touched.` (only when automated review is sufficient);
- one risk line: `Risk High: a Critical finding.` (also when an area and a High finding are present too), `Risk High: a sensitive area touched together with a High finding.`, `Risk Medium: human review required.` or `Risk Low: automated review is sufficient.`

**Points of interest**, each a file, line, reason, title and suggested comment, in this order:

1. every finding at or above the threshold, sorted by severity, file and line, reason `<Severity> <step> finding: <description>`, the finding's title and suggested comment;
2. every sensitive-area entry, path matches first, then the agent's in its order, reason `Sensitive area <area>: <reason>`, the entry's title and suggested comment;
3. the agent's own `points_of_interest` in its order, as given.

**Tags.** In "What to check", in the list and in the diff view, each finding shows one or more tags after its severity badge, naming the kind of problem: `security` (a security weakness), `bug` (incorrect behavior), `performance` (needless slowness or resource use), `code-smell` (a design or code-quality problem that may hide a defect), `maintainability` (hard to understand or change), `test` (missing or wrong tests), `docs` (missing or wrong documentation) and `architecture` (does not fit the project's architecture). Every security review finding has `security`, every architectural review finding `architecture`. An architectural finding shows the origin `Architectural review` and counts toward the severity circles and the recommendation like any other: a High or Critical one requires human review. Points of interest and your line comments have no tags.

### Merged items

After risk assessment, a reconciliation step merges items of "What to check" that are the same issue, share a root cause or share a fix (see [Reconciliation](architecture.md#reconciliation)). A merged row replaces its items in the list and in the diff view:

- it shows the group's title, its severity (the highest of its findings; `Point` when it has only points of interest), its tags, and its origins, for example `code review, architectural review, risk assessment`. A merged security finding keeps its severity, the `security` tag and the `security review` origin;
- a row with a severity is sorted among the findings by severity, file and line; a row of points only sits among the points, where its first item was;
- `Also at: file:line, …` lists the other locations of its items. The row itself sits at its primary location, also in the diff view;
- **Merged from N items** expands, read-only, to each original item: step, severity, `file:line`, title and description;
- it has one suggested comment for the whole group, drafted, checked and submitted like any row, so Submit posts one comment at the primary location.

Merging changes nothing else: the risk level, the recommendation, the rationale and the counts line use the original findings and points. When merging fails the list shows every item unmerged, with one line above it: `Merging related items failed: <reason>. All items are shown.` Results saved before this step have no merged rows and show as before. A re-run can merge differently; drafts on items that are now merged follow the reconciliation rules in [Checked marks and comment drafts](#checked-marks-and-comment-drafts): untouched suggestions are dropped, and an edited draft is kept as a line comment, `No longer flagged by the review.`

### Validated issues and All findings

After merging, a validation step checks each issue against the code and rewrites it to state only the problem (see [Validation](architecture.md#validation)). When it succeeds, the details page has two tabs:

- **What to check** shows the validated issues. Issues found invalid are left out, except issues from security review: those stay, marked unsure, and are never downgraded, the same way the risk decision counts them. The others show the rewritten text, and their suggested comment, the draft you edit and post, is the rewritten one. A revised severity is shown in the badge, and the list is sorted by it. An issue the validator was unsure about has an `Unsure` badge (hover it for the reason) and `Unsure: <reason>` in its body; what the validator did not check shows as `Not checked: <text>`. Points of interest are not validated and show unchanged. Numbers, checked marks, drafts, Submit, the chat and the Diff view all use this list.
- **All findings** lists every original finding and point of interest, unmerged, with its original text. Each finding has a `Valid`, `Invalid` or `Unsure` badge and the reason; a merged finding has its group's verdict. Points have no badge. The tab is read-only: no checkboxes, comments or chat.

When validation fails, the list shows every issue unvalidated, with one line above it: `Validating issues failed: <reason>. Issues are shown unvalidated.` There is no All findings tab then, nor for a review with validation off or saved before it existed. A re-run replaces untouched suggestions with the new rewrites; edited drafts are kept as usual.

### Resolved items

After a review of a newer commit, the list view shows **Resolved since earlier reviews (N)** below "What to check": items an earlier review reported that the latest review no longer reports. Resolved means only that the latest AI review no longer reports the item; it does not mean a fix was verified. Each row shows `✓ Resolved`, the severity, the title struck through, `file:line` of the commit it was last found on (no link, because the line may have moved), and `last found on <short sha>`; expanding the row shows the description and, if you posted a comment on the item, a `Posted comment` link. The rows are read-only: no checkbox and no comment, and they are not counted in the decision bar or in "N of M checked", and do not appear in the diff view or in the submit dialog. An outdated result keeps its resolved items. Resolved items carry forward across reviews until a later review finds them again; then they drop out of the list. Comparing with the earlier review is part of the merge step (see [Merged items](#merged-items)); when that step fails, nothing is marked resolved.

### Diff view

`?view=diff` on the details page shows the PR's diff for a done review of the current head only. Otherwise it shows one alert: `The diff is shown once the review is done.`, or, when the result is outdated or GitHub answers for another commit, `The diff is shown for the reviewed commit only; the pull request moved to <short head>. Re-run or wait for the new review.` A `gh` error shows `Could not load the diff: <error>`; reloading retries.

- **Source.** `gh api "repos/<owner>/<name>/pulls/<number>/files?per_page=100&page=<p>"`, at most 3 pages. Only the diff view and its endpoints call it; the list view, the point endpoints and polling never do. The parsed diff is kept in memory per PR for the reviewed commit (at most 20 PRs, oldest fetch evicted first; errors are not kept).
- **Limits** (constants): 300 files (then `Only the first 300 files are shown. Open on GitHub for the rest.`), 128 KiB per file patch, 2 MiB of patches in total, 1 MiB per file read by Expand. A file over a limit, a binary file, or one GitHub sends without a patch still gets its header, with `Diff not available (<reason>)`; a renamed file with no changes shows `Renamed without changes`.
- **Left panel.** The files as a folder tree: at each level folders first, then files, by name. A folder whose only content is one folder shares its row (`x/y/z/`). Click a folder to collapse or expand it; all start open. One link per file (base name; on hover the full path, or `old path → new path` for a renamed file; the number of listed items on that file), a `Files with points only` checkbox that also hides folders without such files (needs JavaScript, `static/details.js`; without it every file shows), and a **Points** index: each "What to check" item with its number (`#N`) and title, linked to its block in the diff.
- **Files.** A header with the path (`old → new` for a rename), `+<additions> −<deletions>` and the status, then the hunks: old number, new number, markers, sign, code. Long lines scroll horizontally. The new-side number of a context or added line opens the line comment form below the line (see [Line comments](#line-comments)), or, on a line with your comment, links to it; removed files and deleted lines have none. Between hunks, before the first and after the last (not for added or removed files), `↕ Expand` loads the hidden lines in place.
- **Markers and blocks.** Each item on a new-side diff line gets a numbered marker on that line, linked to its block below the line: the same row as in the list (checkbox, number, badge, title, state) that opens to the same body. A line with your line comment, or with an item whose comment is in the review, also gets a comment marker `C`. Each line comment of the reviewed commit shows open below its line with its editor.
- **Items outside the diff.** An item on an unchanged line is shown on that line, with 3 lines before and after it (clamped to the file; overlapping or touching ranges merged), each range headed `Not changed in this PR` and outlined with a muted band. In a file of the PR the range sits in its gap (the rest of the gap still has `↕ Expand`; old numbers as for Expand); for a file not in the PR (or past the file limit) it is under the file's name in **Other files**, with old = new. Its marker and block are on the line as for diff lines; the line has no comment link, and GitHub threads stay at the top of the file. The file text is read only for paths of such items (agent paths must be safe relative paths), at most 8 at a time within 5 s, and kept with the cached diff (`errNotAvailable` too; errors and timeouts are not kept). Otherwise the item's block is at the top of its file (`Not on a diff line`) or under its name in Other files: line 0 or past the end of the file, a removed or added file, a file without a diff, a binary or >1 MiB file, an unsafe path, or a failed or slow read.
- **Open in diff.** Each item's body links `Open in diff →` to `?view=diff&point=<id>#d-<id>`, which renders that item's block open and highlighted; an unknown `point` is ignored.

Patch and file text are shown as plain text, never as HTML.

### Discussions

The details page shows the PR's existing GitHub review threads ("discussions").

- **Fetch.** Every full page load fetches them with one `gh api graphql --paginate` call (`reviewThreads`, the first 100 comments of each thread, plus the PR's first 100 comments and first 100 submitted reviews; 10 s cap). Fragments use that copy and fetch only when there is none. When the fetch fails the page shows `Could not load GitHub discussions: <error>` and everything else works. Polling never calls GitHub.
- **Placement.** Thread lines refer to the PR's current head, so threads are placed only when the done result is of that commit; otherwise the list view shows `GitHub discussions are shown when the review is of the current head (<short sha>).` In the list view, a row with a line shows the threads on the RIGHT side of that line: a marker with the number of comments in unresolved threads, and in its body the unresolved threads open and resolved ones under a closed `Resolved conversation`. In the diff view, a RIGHT thread goes under the added or context line with its new number, a LEFT thread under the first deleted or context line with its old number. Unresolved threads show open under the line, after the points (`Conversation`); resolved ones are a small `✓` icon at the right edge of the line (`aria-label="Resolved conversation (N comments)"`), a `<details>` that expands the thread in place without JavaScript. Outdated threads, file-level threads and threads whose line is not in the diff go to a block at the top of their file, labelled `Outdated`, `File` or `Line <n>`. Threads on files not in the diff (past the file limit) are not shown. In the diff view each thread block has the anchor `th-<thread id>`; `?view=diff&thread=<id>` renders the resolved `✓` details holding that thread open (an unknown id is ignored).
- **Replies** are drafts: `Reply` saves yours in the pending review (shown as `Pending`), and it is posted only when you submit the review, inside that one review (see [Submitting a review](#submitting-a-review)); they count in `Submit review (N)` and are listed in the dialog. Replies to threads that are gone or locked at submit are not sent and are removed.
- **Resolve / Unresolve** is an immediate GitHub write on that click, the only one outside Submit.
- Thread text (bodies, logins, paths) is untrusted: it is shown as escaped plain text, never as Markdown or HTML, and never put into htmx attributes.
- A review with replies is submitted in three steps (create a pending review, add the replies, submit it). GitHub allows one pending review per user and PR, so if you started a review in GitHub's web UI and left it pending, a submit with replies fails with 422 and nothing is posted; submit or discard that review on GitHub first.

#### Conversations

The third tab, `Conversations` (`?view=conversations`), shows every conversation on the PR in any review state (no result, queued, running, done, failed or outdated). Its pill is the number of unresolved threads; there is none when that is 0 or the fetch failed (then the tab shows `Could not load GitHub discussions: <error>` and the rest of the page works).

- **Review threads** lists every thread of the PR, by anyone: the unresolved ones first in GitHub's order, then the resolved ones, each in a closed `Resolved conversation`. Each thread is headed by `path:line` (`path` for a file or outdated thread), `Outdated` and `Resolved` badges when they apply, `On GitHub` (its first comment) and, when threads are placed (a done review of the current head), `Open in diff →` to its block in the diff view. Below are its comments, Reply, Resolve/Unresolve and Discard reply, which work as in the other views.
- **Conversation** lists the PR's general comments oldest first: its issue comments and the non-empty bodies of submitted reviews (with an `Approved`, `Changes requested`, `Commented` or `Dismissed` badge). Each shows the author, age, text and `On GitHub`. Comments beyond the first 100 comments and 100 reviews are counted in `N more on GitHub`, linked to the PR. With none it shows `No general comments.`
- **Reply to the conversation.** Under the general comments, `Reply` (`Edit reply` once there is one) opens a box labelled `Reply to the conversation` with `Add reply to review`. It saves one reply per PR in the pending review, shown as `Your reply` with `Pending`; empty text deletes it. Nothing is posted then: the reply becomes part of the body of the review you submit next (after the summary), so it appears in GitHub's Conversation and in this section after Submit. It counts in `Submit review (N)` and is listed in the dialog as `Conversation`. If the summary and the reply together exceed GitHub's body limit, or you cannot comment on the PR, GitHub refuses the whole review: the dialog shows the error (502) and nothing is posted.

### Ask the AI reviewer

When the review is done, every AI row (finding, point or merged group) in the list and diff views has a 💬 button next to ⓘ and ↺: **Ask the AI reviewer about this item**. Your own comments and resolved items have none.

- **Panel.** The button opens the `Ask the AI reviewer` panel at the side of the page; the rest of the page stays usable. It shows the selected item (title and `file:line`), the conversation so far and a box for your question. Click another item's 💬 to ask about that one: the conversation stays. ✕ hides the panel without ending the chat.
- **Asking.** Type a question (at most 8 KiB) and click **Ask**. The question shows at once at the end of the conversation, the box is cleared, and `Reviewer is thinking…` shows above it. The box and the button are disabled until the answer comes, which can take a while: the agent reads the checkout of the reviewed commit to check its answer. After an error the question is back in the box, so you can send it again; when the app cannot reach the answer at all, the question is marked `Not answered`. A blank question is not sent. Each turn shows the item it was about (an issue line such as `#3 Missing nil check · server.go:120`, or `General question`), your question and the answer, or the error, or `Thinking…` while it runs. Answers are plain text, never Markdown or HTML. One question runs at a time (`Wait for the current answer`).
- **Reference numbers.** You can refer to any item by its list number, for example `Compare #2 and #5`: the agent gets each item's number and names items as `#N` in its answers. The numbers hold for one review result; a new result may renumber the items.
- **Agent and cost.** The chat uses the agent and model of the review's code review step. Under each answer is its own line in the [AI metrics](#ai-metrics) format, for example `claude · opus · 14s · $0.04`; Codex shows tokens and `no price`, and an answer with no usage report `cost unknown`. Every question sends the whole conversation to the model again, so each new question in a long chat costs more than the one before. Answers are counted in `ai_chat_answers` in `metrics.db` (see [Chat](architecture.md#chat)), not in the review cost queries below.
- **One chat per PR.** There is one chat in the app, about one PR. Reloading the page or switching between the list and diff views shows it again. It ends, and its conversation and temporary files are deleted, when you:
  - submit **Approve** or **Request changes** for that PR (also when the post timed out and may have gone through; not on **Comment**, and not when the submit failed);
  - go back to the dashboard;
  - open another PR's details page;
  - click **Re-run review** for that PR, or the PR is closed or merged;
  - quit myReview.

  A question still running then gets `The chat ended`. When the review results change (a new review finished), the next question starts a new chat, noted `New review results: a new chat was started`.

### Line comments

In the diff view you can comment on any new-side line (context or added) of the reviewed commit, with or without a point on it. A line comment is a draft with the id `c<n>` (n is one more than the highest `c` number in the PR's pending file), the validated file and line, the reviewed commit and an empty source text. It is created in the review (`Draft`), at most one per line and commit, at most 200 per PR. Edit it like any draft (autosave, `Remove from review` / `Add to review`); empty its text to delete it.

The list view shows them after the points in a **Your comments** group, in id order: the badge `Comment`, `file:line` and the state, without number or checkbox, expanding to the editor and `Open in diff →` (`?view=diff#d-c<n>`). An **Outdated** comment (its line is gone in the reviewed commit, see below) shows `file:line (on <short sha of the commit it was written on>)`, the state `Outdated`, the editor, Add/Remove and `Discard` (saves an empty text, which deletes it), without `Open in diff`; the diff view does not place it on any line, and a new comment on its old line is a new comment. An **unflagged** comment (a point draft whose finding is gone) shows `No longer flagged by the review.` above its editor and is a line comment everywhere. They do not count in `N of M checked` or the `What to check` number, but do count in `Submit review (N)`. Submit posts them after the items' comments, inline on the RIGHT side of their line, and marks them `Posted`.

### Checked marks and comment drafts

Checked marks and comment drafts are saved per pull request in `<MYREVIEW_DATA_DIR>/pending/<repo#number, URL-escaped>.json` (`rev`, a counter raised by every change; `checked`, `[{"id","file","line","text"}]`; `useful`, the usefulness marks, `[{"id","file","line","text","value"}]`, left out when there are none; `seen`, the rows whose automatic check on opening is used up, `[{"id","file","line","text"}]`, left out when there are none; `drafts`, `[{"id","file","line","commit","source_text","text","edited","in_review","posted_url","outdated_from","no_longer_flagged"}]`; `replies`, your replies to GitHub threads, `[{"thread","path","line","text"}]`; `general_reply`, your reply to the PR's conversation, left out when there is none; `result`, the result id it was last reconciled with; `rows`, that result's number of rows; `opened_at`, when you first opened the details page after the latest AI result in the current review cycle, and `opened_result`, the id of that result; a full page load sets both when they are empty or the result changed, the `?submitted=` redirect and the page's partial requests never do, and a successful submit clears them while a timed-out one keeps them), written the same way as results. It is a separate file because a re-run or a new commit deletes the result; the pending file stays until the pull request is closed or merged (same rule as results: after a successful fetch of its repository). An unreadable or corrupt file is reported on stderr and the PR starts with no marks and drafts.

- A mark applies to a row while its id, file, line and text (the finding's description or the point's reason) all match; a draft while id, file, line and source text match and its `commit` is the reviewed commit. Other records stay in the file, unchanged, and are not shown or counted.
- **Automatic check.** The first time you open a "What to check" row (in the list or the diff view, including a point opened from an `Open in diff` link), it is checked. You can uncheck it; opening it again later does not check it again. Ticking or unticking a row's box by hand before you open it also turns off its automatic check.
- The editor of an expanded row starts with the suggested comment. The restore icon (↺) above it puts the suggested comment back into the editor, which saves it; an edited draft keeps the state `Edited` (or `Draft edited`). States: `Suggestion` (not in the review, never edited), `Edited`, `Draft` (in the review), `Draft edited`, and `Posted` (read-only editor with a link to the review; also for a finding posted by an earlier version, whose `posted_url` in the result file is still read).
- **Usefulness marks.** With **Collect comment statistics** on in Settings, each finding, point and merged group (not your own line comments) has two buttons after ↺, in the list and the diff view: 👍 **Mark the comment as useful** and 👎 **Mark the comment as not useful**. The pressed one shows the row's mark; click it again to clear the mark. Marks can still be changed after the comment is posted. They are saved and matched like checked marks and are recorded when you submit the review. With the setting off the buttons are hidden and the saved marks are kept.
- Checking, saving, Add/Remove and submitting need JavaScript (htmx); without it the rows still expand.
- A **result id** is the first 16 hex characters of the SHA-256 of a done or failed result's status, head, failed step, reason, findings and points, so an identical re-run keeps it. When a page load or `Reload review` sees a done result whose id differs from `result`, it **reconciles** the pending review (the files below are read with `gh` before, at most 50 files, 20 s in all):
  1. posted drafts, and drafts that already apply to a row of the new result, stay as they are;
  2. untouched suggestions (not edited, not posted) are dropped, even in the review: the new rows show their new suggestions;
  3. an edited finding or point draft moves to a new row of the same kind and file with exactly its source text (no other draft on it; the one on the draft's moved line first), keeping its text, edited and in-review flags;
  4. an edited one with no such row becomes a line comment `c<n>` marked `no_longer_flagged`, text and flags kept;
  5. a line comment (and one from 4) of another commit moves to its line in the new commit: the same line if its text is unchanged, else the only line with that text; when there is none, or the file cannot be read (unsafe path, missing, binary, over 1 MiB, a `gh` error), it stays on its old line with `outdated_from` set to its old commit: the state **Outdated**. Nothing typed is lost;
  6. a checked mark, a seen mark or a usefulness mark moves to a new row with the same file, line and text, other marks are dropped;
  7. `result`, `rows` and `rev` are updated, so a submit dialog opened before is refused.
- **Stale pages.** Every htmx request of the details page sends `results`, the result id the page shows (`static/details.js`). Checking, usefulness marks, saving, Add/Remove, `POST …/drafts` and `POST …/review` require it to be the current result's id, and the point body, excerpt, comment form, Expand and the submit dialog check it when sent; otherwise they answer 409 `New review results arrived; reload the review. Text typed since then was not saved.` and change nothing. The message shows at the bottom of the decision bar (the editor says `Not saved` and keeps its text), in the comment form, or in the dialog.

### Submitting a review

Nothing is posted or approved automatically: only a submitted review posts, through `POST …/review`, under the `gh` login shown on the dashboard. It creates **one** GitHub review (`gh api --method POST repos/<owner>/<name>/pulls/<number>/reviews --input -`) with the decision (`APPROVE`, `REQUEST_CHANGES` or `COMMENT`), the summary and every included comment, in row order. The review body is the summary, then your reply to the conversation if there is one (see [Conversations](#conversations)), separated by a blank line. Comments go to the reviewed commit of a done result (inline on the RIGHT side of their line; line 0 comments go into the review body under `` **`<file>`** ``), otherwise to the PR head. An Outdated comment goes into the body too, headed `` `<file>:<line>` (outdated: written on <short sha>) `` (no `:<line>` for line 0), since its line belongs to an older commit. A comment on a line outside the PR's diff (a file the PR does not change, or a line outside every hunk) goes into the body (points in code a lower [stacked](#stacked-pull-requests) PR added are dropped before that and never reach it), headed `` `<file>:<line>` ``, and the others stay inline. If GitHub still refuses the inline comments (HTTP 422), the review is sent once more with every comment in the body, each headed `` `<file>:<line>` ``. In the list view, and in the editor of such an item, an item or comment whose line is outside the PR diff (a file the PR does not change, or a line outside every hunk) shows an `outside diff` badge, since GitHub cannot place it inline and it goes into the review body.

The dialog (opened by `Submit review (N)` or `Comment or request changes…`) shows:

- the decision radios (on your own PR only `Comment`); changing one reloads the dialog with the summary kept;
- `Summary (optional)`;
- `Comments to post (N)`: each comment's `file:line` and the first line of its text, cut to 80 characters with `…`, or `No comments in this review.`;
- `K of M points are not checked yet. You can still submit.` while points are unchecked (a warning only);
- for Request changes or Comment with no comment: `Add a comment or a summary to request changes.` (or `… to comment.`), and the summary becomes required;
- for an outdated result: a warning that the comments and the decision go to the reviewed commit `<short sha>`, not the current head;
- for Approve: `Approving needs confirmation:` with the reasons and a required "Approve anyway" checkbox, when the results are outdated, there are none yet (unknown, queued, running or on demand), the review was skipped or failed. Human review required (the rationale and the findings above the threshold) is shown in the bar but needs no confirmation;
- `Back to review` (closes the dialog) and a button naming the outcome, such as `Approve`, `Approve and post 2 comments`, `Request changes with 1 comment`, `Comment` or `Post 3 comments`.

The server checks, in order, and on any refusal changes nothing: the event (400); your own PR with Approve or Request changes (409); new commits since the page loaded (409); drafts changed since the dialog opened (`rev`, 409: open the dialog again); for Approve, confirmation lines that changed or are not confirmed (409); Request changes or Comment with no comment, no reply and an empty summary (409); a review of the PR already being submitted (409). After a successful submit every posted comment shows `Posted`, linked to the review, the reply to the conversation is cleared (unless you edited it while the review was being submitted), and `rev` grows, so the same dialog cannot post twice. A `gh` failure posts nothing and the dialog can be submitted again. If `gh` times out (30 s) the message says the review may have been posted, check GitHub; `rev` grows anyway, so a blind resubmit is refused.

- Each details page load asks GitHub for your reviews of the PR (`gh api .../reviews`). When your latest review approves the current head the page shows `You approved commit <short sha>.`; the controls stay. If the check fails, or the `gh` login is not known yet, the page shows `Could not check your approvals on GitHub: <message>`.
- The dashboard's **Status** column shows your own review status first, at most one marker per PR, from your (the `gh` login's) reviews: ✅ `Approved by me`, ⛔ `Changes requested by me` or 💬 `Commented by me`. Your latest review that is not `COMMENTED` or `PENDING` decides, so the latest decision wins: a later `CHANGES_REQUESTED` replaces an approval and a later approval replaces a change request, and a dismissal leaves no marker. A comment after an approval or a change request does not replace it; 💬 shows only when you have no approval or change request (a reply to a review thread counts as a comment). When the deciding review is of an older commit than the head, the marker is dimmed with a dashed outline and its label ends with ` on an older commit`. After your marker, 👥 shows other people's approvals (`Approved by alice, bob`); their change requests and comments are not shown. Until the `gh` login is known every approval counts as others' and your change requests and comments are not shown. The details page's Status line repeats the column's labels, for example `Changes requested by me; approved by alice, bob`, or `none`.
- The Status column and the details page's Status line come from the regular poll, not from this check, so they show a new review by the next poll (at most 60 s). An Approve, Request changes or Comment submitted through myReview shows right away (on an older commit when the reviewed commit is not the head; a Comment only when you have no approval or change request); the next poll replaces it with what GitHub returns, and a poll that started before the submit can hide it until the following one. `gh` returns only the oldest 100 reviews of a PR, so on a PR with more reviews a newer one can be missed and the status can be wrong.
- The dashboard's **CI** column (✓ passing, ✕ failing, ● pending, empty when the PR has no checks) and the details page's CI line and check list come from the same regular poll, so they are at most one poll interval old. `gh` returns at most 100 checks per PR, so on a PR with more some checks are not shown. The details page does not refresh its CI state by itself: reload it to see the latest poll.

## Debug

Turn on **Show debug data** in Settings to get a **Debug** link in the dashboard header, next to Settings. The Debug page lists the app's latest 1,000 log lines, newest first, with the time, the source and the message:

- `app`: what the app writes to its log file, for example a repository fetch that fails (`fetch owner/name: …`, logged when the error changes), a `gh` problem, or a review step that fails or times out (`owner/name#12 code review: failed: …`). These are kept while the setting is off too, so turning it on shows what just went wrong.
- `ui`: JavaScript and htmx errors from the app's pages, with the page and where it happened. These are collected only while the setting is on.
- `skill`: with a [skills folder](configuration.md#skills) set, one line per skill a Claude review step called, for example `owner/name#12 code review: skill myreview:tiny-review loaded` (or `refused`, or `no result` when the step ended first), or `owner/name#12 code review: no skill called`. These are collected only while the setting is on, and only the skill's name is kept.

The page does not refresh by itself; reload it to see new lines. **Clear** empties the list. The lines are kept in memory only and are gone after a restart; the log file `myreview.log` in the data folder keeps the `app` lines. Tokens, passwords, API keys and `Authorization` headers are replaced by `[redacted]`, and no prompt, diff or finding text is logged. Turning the setting off hides the page and its link.

## Statistics

The **Statistics** link in the dashboard header, before Settings, opens a summary of [AI metrics](#ai-metrics) for a time range: 1h, 3h, 6h, 12h, 1d, 7d (the default), 14d, 30d, 60d or 90d, each ending now. The range is in the URL (`/stats?range=1h`), so Reload and Back keep it.

- **Runs**: the runs that started in the range, as total, done, failed and cancelled.
- **Steps**: one row per review step (code, security and architectural review, risk assessment, reconciliation, then any other step), then **Chat answers**, then **Total**. Count, Failures (failed only; cancelled is not a failure), Avg time and p95 time (over all rows, failed and cancelled too; p95 is the nearest rank, so with few rows it is close to the slowest), tokens in, out, cache read + write, and cost.
- **By model**: tokens and cost per model. Review steps only; chat answers do not report models.
- **Cost**: the sum of the priced rows, plus `+ N cost unknown` for the rows without a price: Codex (no price) and rows with no usage report. A group with no priced row shows `cost unknown`, never `$0.00`. The headline `Total cost` is the Total row.
- Each table counts rows by their own start time, so a run that started before the range can have steps inside it: those steps count, the run does not.
- **Charts**: cost per bucket (priced steps and chat answers) and runs started per bucket, on the same time axis. Buckets follow the local clock: 5 minutes for 1h, 15 minutes for 3h, 30 minutes for 6h, an hour for 12h and 1d, a day from midnight for 7d to 30d, and a week from Monday for 60d and 90d. The first bucket starts at the range start and the last ends now. Hover a bar for the bucket's exact cost and runs.

A range with no runs, steps or chat answers shows `No AI activity in this range.` When `metrics.db` could not be opened, the page says so; see `myreview.log`.

Under the title, **AI** and **Your reviews** switch between this view and [Your reviews](#your-reviews-statistics) (`/stats/reviews`), keeping the range.

### Your reviews statistics

The **Your reviews** view sums the [reviews you submitted](#your-reviews) in the range. The range works as for AI: the same presets, 7d by default, each ending now, in the URL (`/stats/reviews?range=1h`). A review counts when it was submitted in the range; a submit whose outcome is `uncertain` (GitHub did not answer in time) never counts.

- **Reviews submitted**: the submits, as total, approvals, change requests and comments, and the number of PRs. A PR reviewed in several rounds counts once in PRs and once per submit in the rest.
- **Speed**: the median and p95 time from opening the details page to submitting, over the reviews that have one, with how many of them do. The median of an even count is the average of the two middle values; p95 is the nearest rank, so with few reviews it is the slowest. `—` when no review is timed.
- **Checking**: the "What to check" rows with a checked mark, of all rows, and the share.
- **AI suggestions**: per step, then Total: the rows with an AI suggested comment, the drafts posted unchanged and after edits, and Used, the posted ones as a share of the suggested (`—` with none suggested). These count each submit by the draft's Edited flag, and drafts on rows without a suggestion count too, so Used can pass 100%.
- **Your own input**: your own line comments and thread replies posted.
- **Comment outcomes and usefulness**: per step, then Total: the points, accepted, accepted after edits, not accepted, 👍, 👎, no mark, and Useful, 👍 as a share of 👍 + 👎 (`—` with no marks). Each point has one row, counted at the latest submit that wrote it. Outcomes compare the posted text with the suggestion, so a comment edited back to the suggestion counts as accepted; this can differ from AI suggestions above. The table needs **Collect comment statistics** on in Settings; without its rows the section says so.
- **By risk**: the reviews and their median time to submit per risk: High, Medium, Low, any other value, then None for reviews without a done result.
- **Charts**: the same buckets as for AI. **Reviews per bucket** stacks the submits by event, bottom to top: Approve (green, solid), Request changes (red, hatched) and Comment (grey, dotted); the legend above shows the same patterns, so the colour is not the only cue. **AI suggestions used per bucket** shows Used, as in the AI suggestions table, for the bucket's submits; a bucket without suggestions has no bar, and the axis stretches when a bucket passes 100%. Hover a bucket on either chart for its exact numbers, for example `Thu 3 Dec 14:00–14:05 · 3 reviews: 2 approve, 0 request changes, 1 comment · 4 of 6 suggestions used (67%)`, or `· no AI suggestions` at the end. In narrow buckets a small part of a bar can be too thin to see; the hover text still counts it.

A range with no counted submits shows `No reviews submitted in this range.`

## AI metrics

Every run that started is also recorded, for good, in `<MYREVIEW_DATA_DIR>/metrics.db`, an SQLite database (mode 0600), and so is every review you submit (see [Your reviews](#your-reviews)). This includes failed runs and dropped ones (a Re-run, a new commit, a closed PR, or quitting), which count with outcome `cancelled` because they cost money too. Nothing is ever deleted from it: closing a PR, pruning results and deleting result files leave it alone, and it has no size cap or retention. Delete the file to start over. The details page never reads it; the [Statistics](#statistics) page reads it read-only.

- `ai_runs`, one row per run: `run_id` (the same as in the result file's `metrics`), `repo`, `number`, `head_sha`, `attempt`, `queued_at`, `started_at`, `finished_at`, `outcome` (`done`, `failed` or `cancelled`), `failed_step`, `threshold`, `threshold_source`, `diff_files`, `diff_bytes` (NULL when the run failed at policy or prepare) and `app_version` (as `GET /healthz` reports it). A run that failed at policy or prepare has no steps.
- `ai_steps`, one row per step that started (`seq` 0, 1, 2, … in the result file's order): `step`, `agent`, `prompt_sha`, `started_at`, `finished_at`, `wall_ms`, `api_ms`, `turns`, the four token counts, `cost_usd`, `status` (`done`, `failed`, `cancelled`), `error_kind`, `items` (NULL unless the step finished) and `requested_model` (the model passed to the agent CLI; NULL for a Codex step with no model and for rows written before this column existed).
- `ai_step_models`, one row per model a step reported, with its own token counts and `cost_usd`: one per claude model, one `codex default` row for codex.
- Times are UTC RFC 3339 text.
- `error_kind`, for failed and cancelled steps only: `timeout`, `cancelled`, `not_found` (unknown agent, or its CLI is not in `PATH`), `exit` (non-zero exit, or a codex failure event), `agent_error` (claude reported an error), `bad_output` (an unreadable reply) or `other`. The failure reason itself stays in the result file only.
- `prompt_sha` is the hex SHA-256 of the step's prompt. It changes when the prompt is edited in Settings, in a `prompt_file` or in `.myreview.json`, so `GROUP BY step, prompt_sha` compares prompt versions.
- Cost has three states. **Priced**: `cost_usd` set (claude). **No price**: tokens set, `cost_usd` NULL (codex). **Unknown**: every usage column NULL and no model rows (the agent was killed or its reply unreadable). Claude's cost is the list price, an estimate, not necessarily what a subscription pays.
- No agent text goes in: no failure reasons, findings, summaries, rationale, points, prompts or code.
- The database is opened at startup. If it cannot be opened, or was written by a newer myReview (left untouched then), the history is off until the next start and only `myreview.log` says so; reviews work as before. A write that fails, or a record that finds the writer 64 records behind, is logged and skipped. Runs still running when quitting takes too long are not recorded.

Examples (months in local time; `-readonly` is safe while myReview runs). `known_usd` sums priced steps only, so it reads `0.00` for codex-only rows; `unknown_steps` counts steps with no report:

```sh
# Cost per month per repository
sqlite3 -readonly "<data dir>/metrics.db" "
SELECT strftime('%Y-%m', r.started_at, 'localtime') AS month, r.repo, COUNT(DISTINCT r.run_id) AS runs,
       printf('%.2f', SUM(s.cost_usd)) AS known_usd,
       SUM(s.input_tokens IS NULL) AS unknown_steps
FROM ai_runs r JOIN ai_steps s USING (run_id) GROUP BY 1, 2 ORDER BY 1, 2;"

# Cost and tokens per model per month
sqlite3 -readonly "<data dir>/metrics.db" "
SELECT strftime('%Y-%m', r.started_at, 'localtime') AS month, m.model,
       printf('%.2f', SUM(m.cost_usd)) AS known_usd,
       SUM(m.input_tokens + m.output_tokens) AS tokens
FROM ai_runs r JOIN ai_step_models m USING (run_id) GROUP BY 1, 2 ORDER BY 1, 2;"
```

### Your reviews

Each review you submit (see [Submitting a review](#submitting-a-review)) adds one row to `review_submissions` (summed on the [Your reviews statistics](#your-reviews-statistics) page), so a PR reviewed in several rounds has one row per submit. Only counts go in: no comment text, summaries, file paths, line numbers, thread ids or code.

- `review_submissions`: `id`, `submitted_at`, `repo`, `number`, `head_sha` (the commit the review was posted on), `run_id` (the AI run whose result you reviewed, joins `ai_runs`; NULL without a done result or when that run is not in the database), `event` (`APPROVE`, `REQUEST_CHANGES`, `COMMENT`), `opened_at`, `seconds_to_submit`, `points_total` (the "What to check" rows), `points_checked` (rows with a checked mark), `ai_suggested` (rows with a comment the agent suggested, not the description or reason it falls back to), `accepted_as_is` and `modified` (row drafts posted unedited and edited), `own_comments` (your line comments posted), `replies` (thread replies posted, plus 1 for a reply to the conversation), `risk`, `recommendation`, `uncertain` and `app_version`. Without a done result `points_*`, `ai_suggested`, `risk` and `recommendation` are 0 or NULL.
- `review_step_counts`, one row per step that has "What to check" rows in the review: `submission_id` (`review_submissions.id`), `step` (`code review`, `security review`, `architectural review`, `risk assessment` for points of interest or `reconciliation` for merged rows, the same values as `ai_steps.step`), `suggested`, `accepted_as_is` and `modified`. A submission's `ai_suggested`, `accepted_as_is` and `modified` are the sums over its step rows; `own_comments` and `replies` have no step.
- `review_comment_outcomes`, only while **Collect comment statistics** is on: one row per "What to check" row (finding, point of interest or merged group; not your own line comments, and a group's members get no rows of their own) of the reviewed result, written by a submit GitHub confirmed (none on an `uncertain` one). Columns: `repo`, `number`, `result_id` (the reviewed result), `point_id` (`f<i>`, `p<i>` or `g<i>`), `head_sha`, `run_id` (as in `review_submissions`), `submitted_at` (the latest submit that wrote the row), `step` (as in `review_step_counts`), `severity` (NULL for a point of interest), `ai_suggested` (0 or 1), `outcome` and `usefulness` (`useful`, `not_useful`, or NULL without a mark) and `app_version`. `outcome` is `accepted` when the row's comment was posted, in this or an earlier submit, with the suggested text (whitespace at the ends ignored, so a comment edited back to the suggestion counts), `accepted_modified` when it was posted with other text, and `not_accepted` when it was not posted. A later submit of the same result updates the rows, so each point keeps one row and the latest outcome and mark win; a new result (a re-run or a new commit) gets new rows. No text, file paths or line numbers go in. With the setting off nothing is written there and the saved marks are not recorded. This table came with schema version 5; an older myReview refuses a file that has it (see above).
- `uncertain` is 1 when GitHub did not answer in time and the review may or may not have been posted. Submitting again then adds a second row. The examples below leave these rows out with `uncertain = 0`. A posted review whose drafts could not be saved afterwards counts as posted (`uncertain = 0`).
- Speed: `opened_at` is the first time you opened the details page after the latest AI result, and `seconds_to_submit` is wall time from then to the submit, so a page opened and left for days counts those days. Both are NULL when the page was not opened in that round (for example, a pending file from before this version).
- Drafts on rows without an AI suggestion count in `accepted_as_is` or `modified` too, so the used share below can pass 100%.

```sh
# Reviews per month and event
sqlite3 -readonly "<data dir>/metrics.db" "
SELECT strftime('%Y-%m', submitted_at, 'localtime') AS month, event, COUNT(*) AS reviews
FROM review_submissions WHERE uncertain = 0 GROUP BY 1, 2 ORDER BY 1, 2;"

# Median time to submit per month (seconds)
sqlite3 -readonly "<data dir>/metrics.db" "
WITH t AS (SELECT strftime('%Y-%m', submitted_at, 'localtime') AS month, seconds_to_submit AS secs
           FROM review_submissions WHERE uncertain = 0 AND seconds_to_submit IS NOT NULL),
     s AS (SELECT month, secs, ROW_NUMBER() OVER (PARTITION BY month ORDER BY secs) AS i,
                  COUNT(*) OVER (PARTITION BY month) AS n FROM t)
SELECT month, n AS reviews, AVG(secs) AS median_seconds
FROM s WHERE i IN ((n + 1) / 2, (n + 2) / 2) GROUP BY month ORDER BY month;"

# How AI comments were used per month
sqlite3 -readonly "<data dir>/metrics.db" "
SELECT strftime('%Y-%m', submitted_at, 'localtime') AS month, SUM(ai_suggested) AS suggested,
       SUM(accepted_as_is) AS as_is, SUM(modified) AS modified, SUM(own_comments) AS own,
       ROUND(100.0 * SUM(accepted_as_is + modified) / NULLIF(SUM(ai_suggested), 0)) AS used_pct
FROM review_submissions WHERE uncertain = 0 GROUP BY 1 ORDER BY 1;"

# How AI comments were used per step and prompt version
sqlite3 -readonly "<data dir>/metrics.db" "
SELECT c.step, s.prompt_sha, SUM(c.suggested) AS suggested, SUM(c.accepted_as_is) AS as_is, SUM(c.modified) AS modified,
       ROUND(100.0 * SUM(c.accepted_as_is + c.modified) / NULLIF(SUM(c.suggested), 0)) AS used_pct
FROM review_step_counts c JOIN review_submissions r ON r.id = c.submission_id
JOIN ai_steps s ON s.run_id = r.run_id AND s.step = c.step
WHERE r.uncertain = 0 GROUP BY c.step, s.prompt_sha ORDER BY 1, 2;"

# Share of comments marked useful per step and prompt version
sqlite3 -readonly "<data dir>/metrics.db" "
SELECT o.step, s.prompt_sha, COUNT(o.usefulness) AS marked,
       ROUND(100.0 * SUM(o.usefulness = 'useful') / NULLIF(COUNT(o.usefulness), 0)) AS useful_pct
FROM review_comment_outcomes o JOIN ai_steps s ON s.run_id = o.run_id AND s.step = o.step
GROUP BY o.step, s.prompt_sha ORDER BY 1, 2;"
```
