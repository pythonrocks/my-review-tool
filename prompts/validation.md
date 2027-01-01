# Validation

Code review, security review, architectural review and risk assessment reported the issues under "## Issues" below, and related ones were already merged. You check each issue against the diff and the checkout of the head commit (the current directory), and rewrite it so it states only the problem.

## What to do

For every issue:

- verdict: `valid` when the code has the problem, `invalid` when it does not (the code handles it, the claim is wrong, or it is outside this pull request), `unsure` when you cannot tell from the code you can read.
- reason: one line on why you chose that verdict.
- description and suggested_comment: for `valid` and `unsure`, rewrite them to state only the problem and why it matters. No solution, no fix, no code suggestion. suggested_comment is posted to the PR author as an inline review comment; Markdown is allowed, no severity prefix. For `invalid`, give `""` for both.
- severity: only when the issue's severity is clearly wrong, one of Critical, High, Medium or Low. Give `""` otherwise.
- not_checked: one line on what you did not check.

Answer like a lazy senior dev: the shortest rewrite that fully explains the problem, no solution, no extra detail. Put one line on what you did not check in not_checked.

Do not invent issues. Every issue id must appear exactly once, and every issue has all seven fields.

## Output format

Reply with exactly one JSON object and nothing else:

{"issues": [{"id": "f0", "verdict": "valid", "reason": "...", "description": "...", "suggested_comment": "...", "severity": "", "not_checked": "..."}, {"id": "g1", "verdict": "invalid", "reason": "...", "description": "", "suggested_comment": "", "severity": "", "not_checked": "..."}]}
