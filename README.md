# git-template-patcher

Keep long-lived projects aligned with a template repo without forcing risky git history tricks. `git-template-patcher` computes the template delta and applies it as reviewable, local changes on a fresh patch branch.

## Why this exists (where plain git falls short)

Git is excellent at tracking a single repository history, but template maintenance is a different problem:

- A generated project usually diverges quickly, so merging or rebasing from the template is noisy and conflict-heavy.
- The template and active project often do not share a clean ancestor relationship that supports straightforward syncs.
- You usually want template updates only (not every repo-specific change), filtered by the template’s own ignore rules.
- Teams need a safe, reviewable update step instead of rewriting history or relying on brittle copy/paste sync scripts.

`git-template-patcher` addresses this by generating one consolidated patch from template baseline -> template latest (respecting template `.gitignore`) and applying it on a new branch so you can inspect, test, and commit intentionally.

## Install (recommended)

### Homebrew

```bash
brew install aegion-dynamic/tap/git-template-patcher
```

### Go

Requires Go `>= 1.22`.

Install latest tagged version:

```bash
go install github.com/aegion-dynamic/git-template-patcher@latest
```

Install a specific version:

```bash
go install github.com/aegion-dynamic/git-template-patcher@v0.1.0
```

Verify:

```bash
git-template-patcher --help
```

## Usage

Run from inside the active project directory:

```bash
cd /path/to/active-project
git-template-patcher --template /path/to/template-repo
```

Or pass the active project path explicitly:

```bash
git-template-patcher --template /path/to/template-repo --project /path/to/active-project
```

## Workflow (Git commands)

```mermaid
flowchart TB
  A["Start git-template-patcher"] --> B[Resolve active project dir]
  B --> C[Baseline commit]
  C --> C1["git rev-list --max-parents=0 HEAD"]

  A --> D{Template is URL?}
  D -->|yes| D1["git clone --no-tags --depth 1 <template-url> <clone-dir>"]
  D -->|no| D2["Use local template repo path"]

  D1 --> E[Template latest commit]
  D2 --> E
  E --> E1["git rev-parse --verify HEAD"]
  E --> E2["git rev-parse HEAD"]

  C1 --> F[Enumerate tracked paths]
  E2 --> F
  F --> F1["git ls-tree -r --format='%(objectmode)|%(objecttype)|%(path)' <commit>"]

  F --> G[Filter via template .gitignore]
  G --> G1["git check-ignore -z --stdin <candidate-paths>"]

  G1 --> H{Any included paths?}
  H -->|no| H0[Write audit milestones and exit]
  H -->|yes| I[Generate consolidated patch]

  I --> I1[Create temp patch repo]
  I1 --> I2["git init && git config user.name/user.email"]
  I2 --> I3["Materialize baseline paths via git cat-file -p <baseline>:<path>"]
  I3 --> I4["git add -A && git commit -m 'baseline'"]
  I4 --> I5["Materialize template-latest-filtered paths (and deletions)"]
  I5 --> I6["git add -A && git commit -m 'template-latest-filtered'"]
  I6 --> I7["git diff --binary <baselineOID>..<templateOID> > consolidated.patch"]

  I7 --> J[Checkout patch branch]
  J --> J1["Determine default branch tip (symbolic-ref/show-ref/rev-parse)"]
  J1 --> J2["git checkout -b <branch> <defaultCommit>"]

  J2 --> K[Apply patch]
  K --> K1["git apply --whitespace=fix consolidated.patch"]
  K1 --> K2["Stage intended paths (git add -- <paths>, git add -u -- <tracked-deletions>)"]
  K2 --> L["Leave changes uncommitted for user review"]

  L --> M[Write final audit milestone + print result]
```

## Versioning / tags

Releases use semantic version tags in the `vMAJOR.MINOR.PATCH` format (for example `v0.1.0`).

Pushing a matching tag runs GoReleaser, which publishes GitHub Release binaries and updates the formula in [`aegion-dynamic/homebrew-tap`](https://github.com/aegion-dynamic/homebrew-tap).

```bash
git tag v0.1.0
git push origin v0.1.0
```

Tagged installs via Go also pin exactly:

```bash
go install github.com/aegion-dynamic/git-template-patcher@v0.1.0
```

## Releasing (maintainers)

One-time setup before the first tag:

1. Create a GitHub PAT with write access to [`aegion-dynamic/homebrew-tap`](https://github.com/aegion-dynamic/homebrew-tap) (Contents: Read and write).
2. Add it as repository secret `HOMEBREW_TAP_GITHUB_TOKEN` on this repo (`Settings` → `Secrets and variables` → `Actions`).
3. Tag and push `vMAJOR.MINOR.PATCH` to trigger [`.github/workflows/release.yml`](.github/workflows/release.yml).

After the workflow succeeds, confirm the release assets on GitHub and that `Formula/git-template-patcher.rb` was updated in the tap, then smoke-test:

```bash
brew install aegion-dynamic/tap/git-template-patcher
git-template-patcher --help
```

