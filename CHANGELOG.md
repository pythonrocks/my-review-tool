# Changelog

## [1.5.0](https://github.com/pythonrocks/my-review-tool/compare/v1.4.0...v1.5.0) (2027-01-01)


### Features

* add the validation step after reconciliation, with its prompt, schema, settings and stored verdicts ([#61](https://github.com/pythonrocks/my-review-tool/issues/61)) ([38020bd](https://github.com/pythonrocks/my-review-tool/commit/38020bda5be442ae77bfe6d7f7f49516ff485f00))
* detect stacked PRs, group them on the dashboard and add a Stack panel to the details page ([#50](https://github.com/pythonrocks/my-review-tool/issues/50)) ([8c419e6](https://github.com/pythonrocks/my-review-tool/commit/8c419e630bc1ce6280d0e8a7ebba8861e25f2c31))
* drop review points in code from lower stacked PRs and report a summary count ([#54](https://github.com/pythonrocks/my-review-tool/issues/54)) ([c678d57](https://github.com/pythonrocks/my-review-tool/commit/c678d575beffaf7a869553e0a76bf1462b08a57d))
* give review agents stack context and the lower PRs' diffs ([#52](https://github.com/pythonrocks/my-review-tool/issues/52)) ([4f5a8fb](https://github.com/pythonrocks/my-review-tool/commit/4f5a8fb03541d9863b3e7502c10298d850648a00))
* hide the user's own pull requests from the dashboard and do not review them automatically ([#56](https://github.com/pythonrocks/my-review-tool/issues/56)) ([f9e2dfc](https://github.com/pythonrocks/my-review-tool/commit/f9e2dfc07e92d7664d543d39ad29310afa62ba3b))
* mark stacked PR reviews outdated when the base moves and hint a rebase after retarget ([#53](https://github.com/pythonrocks/my-review-tool/issues/53)) ([e02eb67](https://github.com/pythonrocks/my-review-tool/commit/e02eb671d36406a88439a6fff1f3a44f218e1249))
* recompute risk and recommendation from validated issues, with the security guard ([#62](https://github.com/pythonrocks/my-review-tool/issues/62)) ([b553e04](https://github.com/pythonrocks/my-review-tool/commit/b553e04d8ff90348c5dcd46135a93bab1ae70c69))
* send the What to check number to the chat agent and show #N in the list ([#60](https://github.com/pythonrocks/my-review-tool/issues/60)) ([127c3d9](https://github.com/pythonrocks/my-review-tool/commit/127c3d9120acfa524c388f28ce64ebf5cd7f53cf))
* show a numbered issue line above each chat question ([#57](https://github.com/pythonrocks/my-review-tool/issues/57)) ([d483510](https://github.com/pythonrocks/my-review-tool/commit/d4835101130cfdfebfb7e1844851427cd6c6eb83))
* show CI check status on the dashboard and the details page ([#58](https://github.com/pythonrocks/my-review-tool/issues/58)) ([a65a28e](https://github.com/pythonrocks/my-review-tool/commit/a65a28ecad3b88e70d28c20435f23768ceb39f49))
* show validated issues in What to check and add a read-only All findings tab ([#63](https://github.com/pythonrocks/my-review-tool/issues/63)) ([7bad95b](https://github.com/pythonrocks/my-review-tool/commit/7bad95b9dc34b37e7690fc1c934add76b62c4db4))


### Bug Fixes

* line up Details and Run/Re-run buttons on the dashboard ([#59](https://github.com/pythonrocks/my-review-tool/issues/59)) ([31cc6af](https://github.com/pythonrocks/my-review-tool/commit/31cc6af9823619578a2e378899bf7be994464c0a))
* show a failed review as a ⚠ badge with the message on hover ([#55](https://github.com/pythonrocks/my-review-tool/issues/55)) ([57f37e3](https://github.com/pythonrocks/my-review-tool/commit/57f37e3e20ea74823463a9b683165b820fa5f7c4))

## [1.4.0](https://github.com/pythonrocks/my-review-tool/compare/v1.3.0...v1.4.0) (2026-12-10)


### Features

* add a setting to turn automatic reviews off ([#44](https://github.com/pythonrocks/my-review-tool/issues/44)) ([e05e6de](https://github.com/pythonrocks/my-review-tool/commit/e05e6de36cbfe94305f6fbc79a006acf91fa5f7e))
* check a review point automatically the first time it is opened ([#48](https://github.com/pythonrocks/my-review-tool/issues/48)) ([79e4e79](https://github.com/pythonrocks/my-review-tool/commit/79e4e792e82fd81bdc5d4d74d06f8cd985927679))


### Bug Fixes

* one-click Approve works after checks and marks, shows a fresh dialog when posted content changed ([#47](https://github.com/pythonrocks/my-review-tool/issues/47)) ([f3414b2](https://github.com/pythonrocks/my-review-tool/commit/f3414b287482fc3aa8faff9537f74a5837321eee))
* redirect an unknown PR on the details route to the dashboard with an error toast ([#49](https://github.com/pythonrocks/my-review-tool/issues/49)) ([467c260](https://github.com/pythonrocks/my-review-tool/commit/467c260b624e77d592f1510ed2ecf6134803a87f))

## [1.3.0](https://github.com/pythonrocks/my-review-tool/compare/v1.2.0...v1.3.0) (2026-12-04)


### Features

* add a Conversations tab to the review details page ([#29](https://github.com/pythonrocks/my-review-tool/issues/29)) ([20ce964](https://github.com/pythonrocks/my-review-tool/commit/20ce964f1a987fac9a1d5f5e9ef8bbdd0ba0b61b))
* add a Debug page behind the Show debug data setting ([#35](https://github.com/pythonrocks/my-review-tool/issues/35)) ([3770bdf](https://github.com/pythonrocks/my-review-tool/commit/3770bdf935543f50b0b79f1b1ab114cab8abeecf))
* add a Statistics page for AI metrics ([#41](https://github.com/pythonrocks/my-review-tool/issues/41)) ([d31ecd1](https://github.com/pythonrocks/my-review-tool/commit/d31ecd15fa23e0d0024a9e9f379886f3a71b9b47))
* add a Your reviews statistics page ([#42](https://github.com/pythonrocks/my-review-tool/issues/42)) ([9bb0d59](https://github.com/pythonrocks/my-review-tool/commit/9bb0d59c20ac02448213007d61aae2a64a9be5be))
* add an architectural review step ([#25](https://github.com/pythonrocks/my-review-tool/issues/25)) ([5dee9a6](https://github.com/pythonrocks/my-review-tool/commit/5dee9a6b43b7146c2f74dfa8ab971b12ca743d08))
* add charts to the Your reviews statistics page ([#43](https://github.com/pythonrocks/my-review-tool/issues/43)) ([36a0ad5](https://github.com/pythonrocks/my-review-tool/commit/36a0ad5da31ad2055843f43cc29bb5eeb1f2b59d))
* add the AI reviewer chat backend ([#31](https://github.com/pythonrocks/my-review-tool/issues/31)) ([f7ca219](https://github.com/pythonrocks/my-review-tool/commit/f7ca219a513300343e7ef74be720851f907c00da))
* chat with the AI reviewer from the review details page ([#32](https://github.com/pythonrocks/my-review-tool/issues/32)) ([f47f168](https://github.com/pythonrocks/my-review-tool/commit/f47f1686288c7684e4108fb786a2b8a8f2508949))
* fetch base-branch architecture docs for review ([#24](https://github.com/pythonrocks/my-review-tool/issues/24)) ([eda7f19](https://github.com/pythonrocks/my-review-tool/commit/eda7f19fa35cdad4f6a4dd90aa57130b55e313c5))
* hide draft pull requests on the dashboard by default ([#37](https://github.com/pythonrocks/my-review-tool/issues/37)) ([df29de6](https://github.com/pythonrocks/my-review-tool/commit/df29de6954b8b0dd8bc4c049f68f2681cc19219b))
* hide skipped pull requests by default ([#17](https://github.com/pythonrocks/my-review-tool/issues/17)) ([e22d423](https://github.com/pythonrocks/my-review-tool/commit/e22d42300d1f13a2d304bc066f2815dde6508c32))
* keep earlier review items and mark resolved ones via reconciliation ([#26](https://github.com/pythonrocks/my-review-tool/issues/26)) ([f5c377e](https://github.com/pythonrocks/my-review-tool/commit/f5c377e28c85c6d7f62a8b7c41e9847740077b39))
* mark review items whose line is outside the PR diff ([#33](https://github.com/pythonrocks/my-review-tool/issues/33)) ([9c87af0](https://github.com/pythonrocks/my-review-tool/commit/9c87af0730e982b865ea470e84905c7a74671364))
* mark suggested comments as useful or not useful ([#39](https://github.com/pythonrocks/my-review-tool/issues/39)) ([e212ecc](https://github.com/pythonrocks/my-review-tool/commit/e212ecc85b0866543481bcab163fb1c8bfcb571d))
* record comment outcomes and usefulness in the metrics database ([#40](https://github.com/pythonrocks/my-review-tool/issues/40)) ([399289e](https://github.com/pythonrocks/my-review-tool/commit/399289ec08a573832825e8c9657a6f1cba82b8b2))
* reload the details page when the awaited review finishes ([#20](https://github.com/pythonrocks/my-review-tool/issues/20)) ([107b1ce](https://github.com/pythonrocks/my-review-tool/commit/107b1ce45d8242acf17ba45bd97eaf0e211018de))
* reply to the PR conversation from the Conversations tab ([#30](https://github.com/pythonrocks/my-review-tool/issues/30)) ([4e2aeee](https://github.com/pythonrocks/my-review-tool/commit/4e2aeee3c30b073296d00170df606910a950dcde))
* show resolved earlier items on the review details page ([#28](https://github.com/pythonrocks/my-review-tool/issues/28)) ([b83cd2d](https://github.com/pythonrocks/my-review-tool/commit/b83cd2dc6e57261d4766e75bab9b125fb858ddbd))
* show the chat question at once with a progress indicator ([#38](https://github.com/pythonrocks/my-review-tool/issues/38)) ([5968d82](https://github.com/pythonrocks/my-review-tool/commit/5968d82c336d955a0e3b30576fc1ce67cf5d5b42))
* show the diff view's file list as a folder tree ([#27](https://github.com/pythonrocks/my-review-tool/issues/27)) ([24e9a16](https://github.com/pythonrocks/my-review-tool/commit/24e9a1698de8e5a1dc75f1d1a1c3f890ea8d108f))
* show the review agent's skill calls on the Debug page ([#36](https://github.com/pythonrocks/my-review-tool/issues/36)) ([0860a82](https://github.com/pythonrocks/my-review-tool/commit/0860a822d97f1450e93ba31a5dde3e18900e701a))
* show the reviewed and current head commit in the details header ([#19](https://github.com/pythonrocks/my-review-tool/issues/19)) ([5e932d9](https://github.com/pythonrocks/my-review-tool/commit/5e932d9e9d1ab1e42565cead869d0e65d8e11153))


### Bug Fixes

* post only comments outside the PR diff in the review body ([#34](https://github.com/pythonrocks/my-review-tool/issues/34)) ([65f1ac5](https://github.com/pythonrocks/my-review-tool/commit/65f1ac5858d38a0a81fc9aabfe4205880558d5ac))
* show a newly added repository's pull requests within seconds of Save ([#18](https://github.com/pythonrocks/my-review-tool/issues/18)) ([dbb6946](https://github.com/pythonrocks/my-review-tool/commit/dbb6946b5f1e55382f9d2e9d29ee19bdba0e0136))

## [1.2.0](https://github.com/pythonrocks/my-review-tool/compare/v1.1.0...v1.2.0) (2026-11-30)


### Features

* choose the model per review step, Claude defaults to opus ([#11](https://github.com/pythonrocks/my-review-tool/issues/11)) ([2c0fc0d](https://github.com/pythonrocks/my-review-tool/commit/2c0fc0d9b7e5a8f12e6fb6b489ee913a2e034acf))
* optional skills_dir so review prompts can use skills ([#9](https://github.com/pythonrocks/my-review-tool/issues/9)) ([47fef9b](https://github.com/pythonrocks/my-review-tool/commit/47fef9b25e4577bcf3fc25e46592e7168fbd905b))
* reconciliation step that merges duplicate and related review items ([#14](https://github.com/pythonrocks/my-review-tool/issues/14)) ([08940fa](https://github.com/pythonrocks/my-review-tool/commit/08940fab94d2e2910d7e7bccffe144772a827675))
* set the skills folder and the model per step on the Settings page ([#12](https://github.com/pythonrocks/my-review-tool/issues/12)) ([20043ce](https://github.com/pythonrocks/my-review-tool/commit/20043cefbe6b69c107cff2c3d9875c7096f9c401))
* show merged review items as one row with its originals ([#15](https://github.com/pythonrocks/my-review-tool/issues/15)) ([ee720b8](https://github.com/pythonrocks/my-review-tool/commit/ee720b85773a44d593b4d788e1d3b4abb20da51f))


### Bug Fixes

* keep a PR's list position while its review reruns ([#16](https://github.com/pythonrocks/my-review-tool/issues/16)) ([e361ded](https://github.com/pythonrocks/my-review-tool/commit/e361ded26ca149662f591382051e9fb58e8b7154))
* kill processes forked into the agent's process group during cancel ([#13](https://github.com/pythonrocks/my-review-tool/issues/13)) ([3d5b537](https://github.com/pythonrocks/my-review-tool/commit/3d5b5379865fc0580fe4529fd2f39c4a2b1e81cf))

## [1.1.0](https://github.com/pythonrocks/my-review-tool/compare/v1.0.1...v1.1.0) (2026-11-24)


### Features

* kind tags on findings next to the severity badge ([#8](https://github.com/pythonrocks/my-review-tool/issues/8)) ([a194c4c](https://github.com/pythonrocks/my-review-tool/commit/a194c4cd259484cd4de90f888a8716c6f86de41d))
* one editable comment per point with description and original comment in tooltips ([#3](https://github.com/pythonrocks/my-review-tool/issues/3)) ([f8a8e70](https://github.com/pythonrocks/my-review-tool/commit/f8a8e7030ac6e7e618e5606c6ec4a0a59f5599d9))
* show PR diff stats on the list and details views ([#6](https://github.com/pythonrocks/my-review-tool/issues/6)) ([732d719](https://github.com/pythonrocks/my-review-tool/commit/732d71948ff97e9945741122f719c0bbc66dce4d))
* status column with approved, changes requested and commented markers ([#5](https://github.com/pythonrocks/my-review-tool/issues/5)) ([68cfe0b](https://github.com/pythonrocks/my-review-tool/commit/68cfe0b174dc1ffa6013444e857673e965b8681d))


### Bug Fixes

* send each response as one write so the Diff tab does not hang ([#7](https://github.com/pythonrocks/my-review-tool/issues/7)) ([ef1b127](https://github.com/pythonrocks/my-review-tool/commit/ef1b12757bc3c348961735bf56bef13f4a41992d))

## [1.0.1](https://github.com/pythonrocks/my-review-tool/compare/v1.0.0...v1.0.1) (2026-11-22)


### Documentation

* commits and releases section in CLAUDE.md ([9ffb54a](https://github.com/pythonrocks/my-review-tool/commit/9ffb54a33732656c0dbdd8282197af3a5538d465))

## 1.0.0 (2026-11-22)

First public release of **myReview**: a personal pull request review dashboard for macOS. It runs AI code review, security review and risk assessment on the open PRs of the repositories you watch, using your own `claude` or `codex` CLI. You check the points it lists, edit the suggested comments and submit one GitHub review.

### Highlights

* **Dashboard**:
  * open PRs of your watched repositories, refreshed live
  * PRs that request your review come first, with a ⭐ column
  * per-severity finding counts, risk and recommendation
  * your approvals
  * instant filters (org, repo, author, risk, recommendation, hide skipped, hide approved by me) that are kept when you come back from a PR
* **AI review pipeline**:
  * code review, security review and risk assessment, run on a sandboxed checkout of each PR with Claude or Codex
  * results are saved across restarts and marked outdated when new commits arrive
  * automatic review for recent PRs (`auto_review_max_age`), on demand for older ones, and Re-run at any time
* **Details page**:
  * a decision bar and a "What to check" list
  * a diff view with inline points, gutter markers and code excerpts; points outside the diff are shown in place as "Not changed in this PR"
  * keyboard navigation (`j`/`k`, `c`)
* **One GitHub review**:
  * check points, edit the suggested comments, add your own line comments, reply to and resolve existing discussion threads
  * submit everything as a single review (comment, approve or request changes) from a confirmation dialog
* **Repository policy**: a `.myreview.json` on the default branch sets that repository's severity threshold, sensitive areas and prompts.
* **Skip rules**: skip Dependabot, release or other PRs by label, title or author.
* **Settings and first launch**:
  * a welcome page and Settings window: watched repositories with autocomplete, Claude or Codex, editable prompts
  * status checks for `gh`, `claude` and `codex`
  * changes apply live, without a restart
* **AI metrics**:
  * cost, time, model and per-step details on each review
  * every run and every submitted review is recorded in a local `metrics.db` (SQLite), with example queries in the docs
* **macOS app**:
  * a universal (Apple Silicon and Intel) Wails app with a menu-bar icon, menus and a single instance
  * no network listener: the UI is served inside the app window
  * data stays in `~/Library/Application Support/myReview`
