# Patch generation and application walkthrough

This document explains, end-to-end, how `git-template-patcher` updates an “active project” from a “git template”.

It is written as a code walkthrough: each section maps directly to functions and files in this repository.

## High-level overview

At a high level, the tool:

1. Resolves the active project repo (local only).
2. Determines a baseline commit in the active project (the single root commit).
3. Resolves the template repo:
   - clones it if `--template` is a URL
   - otherwise uses the local git repo at that path
4. Enumerates tracked file paths and filters them using the template’s `.gitignore`.
5. Builds a consolidated patch by generating diffs between two temporary commits in a fresh temp git repo.
6. Creates a patch branch in the active project and applies the consolidated patch.
7. Commits the updated branch.

A `patch-audit.log` is written into the active project directory to record milestones + every executed command + results.

For `patch-audit.log` event formats, see: [`docs/audit-log-schema.md`](docs/audit-log-schema.md).

## Entry point and CLI parsing

### `main.go`
`main.go` defines the CLI flags using Kong:
- `--template` (URL or local path) -> `CLI.Template`
- `--project` (local repo root; defaults to `"."`) -> `CLI.Project`
- `--workdir` -> `RunOptions.Workdir`
- `--branch-prefix` -> `RunOptions.BranchPrefix`
- `--keep-workdir` -> `RunOptions.KeepWorkdir`

Then it calls:
- `patcher.Run(ctx, patcher.RunOptions{ ... })`

File:
- [`main.go`](main.go)

## Orchestration: from input to patch

### `internal/patcher/patcher.go` (`patcher.Run`)
The core algorithm lives in:
- [`internal/patcher/patcher.go`](internal/patcher/patcher.go)

`func Run(ctx context.Context, opts RunOptions) error`

#### 1) Initialize options and start `patch-audit.log`

`Run(...)` resolves:
- `activeAbs := filepath.Abs(opts.ActiveProject)`

Then writes:
- `patch-audit.log` into `activeAbs` via `gitutil.NewAuditLogger(...)`

It also creates:
- `runner := gitutil.NewRunner(10*time.Minute, audit)`

Every external command executed afterwards goes through this runner, which logs a `command` event per invocation.

Audit milestones used by this phase:
- `validate_active_repo`

#### 2) Validate active project is a git work tree

`ensureGitWorkTree(...)` runs:
- `git rev-parse --is-inside-work-tree`

File:
- [`internal/patcher/patcher.go`](internal/patcher/patcher.go)
- [`internal/gitutil/gitutil.go`](internal/gitutil/gitutil.go)

#### 3) Baseline selection: the active project root commit

Baseline is “the representative commit when the repository was created”.

In this implementation, that is defined as the **single root commit**:
- `baselineCommit, err := FindBaselineRootCommit(...)`

`FindBaselineRootCommit(...)` uses:
- `git rev-list --max-parents=0 HEAD`

If more than one root commit exists, the tool errors out.

File:
- [`internal/patcher/baseline.go`](internal/patcher/baseline.go)

#### 4) Template resolution (clone only for URLs)

The tool decides whether `opts.TemplateInput` “looks like a URL” using:
- `templateIsURL := isProbablyURL(opts.TemplateInput)`

If it’s a URL:
- it creates a temp directory
- runs `git clone --no-tags --depth 1 <url> <cloneName>`

If it’s not a URL:
- it uses the directory path directly (`resolveAbs`)

Then it validates:
- `git rev-parse --verify HEAD`

Latest template commit is:
- `templateLatestCommit := git rev-parse HEAD`

File:
- [`internal/patcher/patcher.go`](internal/patcher/patcher.go)

#### 5) Enumerate tracked paths at baseline and template HEAD

The tool uses “tracked tree entries” as the candidate file set.

It enumerates both commits with:
- `EnumerateTree(ctx, runner, repoDir, commit)`

Implementation details in:
- [`internal/patcher/paths.go`](internal/patcher/paths.go)

`EnumerateTree(...)` runs:
- `git ls-tree -r --format="%(objectmode)|%(objecttype)|%(path)" <commit>`

It returns:
- `map[string]PathMeta` keyed by repo-relative path
- `PathMeta.ObjectMode` (e.g. `100644`, `100755`, `120000`)
- `PathMeta.Type` (currently expected to be `blob`)

The candidate set is the union of:
- all baseline tracked paths
- all template tracked paths

#### 6) Filter candidates using the template’s `.gitignore`

The “include/exclude paths” policy is applied using template semantics:
- it runs `git check-ignore` from inside the template repo directory

This is implemented by:
- [`internal/patcher/ignore.go`](internal/patcher/ignore.go)

Implementation details:
- the tool NUL-delimits candidate paths via stdin
- runs:
  - `git check-ignore -z --stdin`
- removes any paths reported as ignored from the candidate set

If, after filtering, there are no included paths:
- `no_non_ignored_paths` is logged
- the tool exits early

File:
- [`internal/patcher/ignore.go`](internal/patcher/ignore.go)

## Consolidated patch generation (temporary patch repo)

The tool generates one consolidated patch by creating a temporary git repo and making two commits inside it:

1. **Commit A (“baseline”)**: populate included paths from the active project baseline commit.
2. **Commit B (“template-latest-filtered”)**: populate included paths from the template latest commit, or delete them when they don’t exist.

Then it runs a diff between those two commits to produce the consolidated patch.

### `internal/patcher/patchrepo.go`

Main entry:
- `CreatePatchRepoAndGeneratePatch(...)`

#### 1) Create temp repo and set author identity

Runs:
- `git init`
- `git config user.email ...`
- `git config user.name ...`

#### 2) Commit A: materialize baseline paths

For each `includedPath` present in `baselineEntries`:
- `materializePath(...)` writes the file content into the patch repo working tree

`materializePath(...)` uses:
- `git cat-file -p <commit>:<path>`
- interprets object mode:
  - `100644` and `100755`: writes bytes to a file, optionally chmod for `100755`
  - `120000`: treats it as a symlink target and writes a symlink

Then:
- `git add -A`
- `git commit -m baseline`

It records:
- `baselineOID := git rev-parse HEAD`

#### 3) Commit B: materialize template-latest paths (or deletions)

Before materializing commit B, it removes every included path from the working tree.

Then for each included path present in `templateEntries`:
- it materializes the file content from `templateLatestCommit`

If a path is absent from template latest, it remains deleted in Commit B.

Then:
- `git add -A`
- `git commit -m template-latest-filtered`

It records:
- `templateOID := git rev-parse HEAD`

#### 4) Generate the consolidated patch

The consolidated patch is:
- `git diff --binary <baselineOID>..<templateOID>`

Written to:
- `<patchRepoDir>/consolidated.patch`

Milestones emitted here include:
- `patch_repo_commits` (includes baselineOID and templateOID)

File:
- [`internal/patcher/patchrepo.go`](internal/patcher/patchrepo.go)

## Applying the patch on the active project

### Default branch resolution

`Run(...)` calls:
- `FindDefaultBranchTip(...)` to get:
  - a ref hint
  - the commit SHA to branch from

This function tries:
1. `refs/remotes/origin/HEAD`
2. `refs/remotes/upstream/HEAD`
3. `refs/heads/main` then `refs/heads/master`
4. fallback: `HEAD`

File:
- [`internal/patcher/baseline.go`](internal/patcher/baseline.go)

### Create a patch branch

`Run(...)` generates a timestamped suffix and builds:
- `<branchPrefix><timestamp>`

Then checks it doesn’t exist and runs:
- `git checkout -b <branchName> <defaultBranch.Commit>`

### Apply and commit

Patch application runs:
- `git apply --whitespace=fix <patchPath>`

Then the tool stages only intended paths:
- existing files: `git add -- <paths>`
- tracked deletions: `git add -u -- <tracked-deletion-paths>`

It intentionally does **not** commit after applying/staging the patch. This lets users:
- inspect the staged diff
- unstage or modify specific files
- create a custom commit message
- split into multiple commits if needed

Finally it logs:
- `patch_branch_ready_uncommitted` milestone including:
  - the branch name
  - baseline commit SHA
  - template latest commit SHA

Files:
- [`internal/patcher/patcher.go`](internal/patcher/patcher.go)

## Notes and limitations (current implementation)

1. **Only blob entries are materialized.**
   - `internal/patcher/patchrepo.go` expects `meta.Type == "blob"`.
   - If the template has submodules (gitlinks) stored as non-blob types, they’re not handled yet.

2. **Baseline selection is strict.**
   - If the active project has multiple root commits, the tool currently errors.

3. **`.gitignore` filtering uses the template repo’s ignore rules** at template `HEAD`.

