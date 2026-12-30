# Git Tools

Built-in git tools for common version-control operations; the write tools go through the normal permission flow.

## Read-only

| Tool | Description |
|------|-------------|
| `git_status` | Working tree status (porcelain) |
| `git_diff` | Unstaged or staged changes (`cached`) |
| `git_log` | Commit history (oneline) |
| `git_show` | A commit, branch or tag (optional diffstat) |
| `git_blame` | Last modification per line |
| `git_branch_list` | Local or remote-tracking branches |
| `git_remote` | Remotes and their URLs |
| `git_stash_list` | Stash entries |
| `pr_delta` | Already-absorbed commits vs the true delta of a PR branch |

## Write tools

| Tool | Parameters |
|------|-----------|
| `git_add` | files to stage |
| `git_commit` | message; message quality checks and advisory warnings |
| `git_stash` | `push` / `pop` / `apply` / `drop` |
| `git_checkout` | switch to a branch, or create one (`create`, `start_point`) |
| `git_revert` | `commit` (required; find it with `git_log`), `no_commit` (stage the revert without committing, to combine several) - a new undo commit, safe for shared branches. For local uncommitted changes use `git_reset` / `git_stash` |
| `git_reset` | `mode` (`soft` unstage only, `mixed` unstage and keep file changes - default, `hard` discard everything), `target` (`HEAD` default, `HEAD~1`, a hash), `files` (unstage these; always mixed) |
| `git_tag` | `action` (`list` default, `create`, `delete`), `name` (required), `message` (annotation; recommended for releases), `commit` (default `HEAD`) |

## Pull-request helpers

- `ci_status` - CI/CD status of the current branch (or a PR's head branch with `pr`) through the `gh` CLI: `status` (latest run), `list` (recent runs), `logs` (failed job logs). See [ci-cd-integration.md](ci-cd-integration.md).
- `merge_preflight` - read-only merge preflight for a PR number: head SHA to pin, checks green on that head, no outstanding changes-requested review, no hold comment/label; concludes `PREFLIGHT: PASS` or `PREFLIGHT: HOLD(reasons)`. With `action=describe|set|unset|test` it manages the `gates.merge.*` configuration.
- `pr_delta(pr_branch, base?, repo_path?)` - separates the commits of a PR branch that are the **true delta** from those whose content already reached the base by another route (a cherry-pick or an equivalent merge), by `git patch-id --stable` (the `git cherry` equivalence). Local git only; run `git fetch` first for fresh remote refs. `base` defaults to the remote default branch resolved from `origin/HEAD`. Output marks each commit `[equivalent]` or `[delta]` with a summary (`N/M commits already absorbed by <base>; true delta = ...; files affected by delta only: ...`); a fully absorbed branch says so. Limits: patch-id compares hunks with context, not intent - the same change applied elsewhere stays `[delta]`; merge commits are skipped, empty commits count as delta.
