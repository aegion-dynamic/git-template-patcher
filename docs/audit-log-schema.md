# `patch-audit.log` schema

The CLI writes a `patch-audit.log` file into the **active project directory** (the directory passed via `--project`, or the current working directory if omitted).

The file is **line-delimited JSON** (JSONL): each line is a single JSON object.

This schema is based on the events emitted by:
- `internal/gitutil/gitutil.go` (`NewAuditLogger`, `AuditLogger.Milestone`, and `AuditLogger.CommandResult`)
- `internal/patcher/patcher.go` (milestone names and commit identifiers)

## Event: `run_start`
Emitted when the log is created.

Shape:

```json
{
  "event": "run_start",
  "path": "/absolute/path/to/active/patch-audit.log",
  "meta": {
    "template_input": "...",
    "active_project": "...",
    "workdir": "...",
    "keep_workdir": false
  }
}
```

## Event: `milestone`
Emitted at key stages of the algorithm.

Shape:

```json
{
  "event": "milestone",
  "name": "baseline_selection_done",
  "details": { "baseline_commit": "..." },
  "timestamp": "2026-01-02T15:04:05.123456789Z"
}
```

### Miletones currently emitted (high-signal names)
Some examples emitted by `internal/patcher/patcher.go` and `internal/patcher/patchrepo.go`:

- `validate_active_repo` (details: `active_dir`)
- `baseline_selection_done` (details: `baseline_commit`)
- `template_resolution_done` (details: `template_dir`)
- `template_latest_commit` (details: `template_latest_commit`)
- `ignore_filter_start` / `ignore_filter_done` (details include counts)
- `no_non_ignored_paths` (details include `baseline_commit` and `template_commit`)
- `patch_generation_done` (details include `patch_path`, `patch_repo_baseline`, `patch_repo_template`)
- `patch_repo_commits` (details include `patch_repo_dir`, `baseline_oid`, `template_oid`)
- `default_branch_tip` (details include `default_ref`, `default_commit`)
- `checkout_patch_branch_start` (details include `branch`)
- `patch_branch_ready_uncommitted` (details include `branch`, `template_commit`, `baseline_commit`, `index_state`)

## Event: `command`
Emitted for every external process invocation routed through `internal/gitutil.Runner`.

Shape:

```json
{
  "event": "command",
  "timestamp": "2026-01-02T15:04:05.123456789Z",
  "result": {
    "command": "git rev-parse HEAD",
    "dir": "/absolute/path/to/repo",
    "exit_code": 0,
    "stdout": "...",   // present when non-empty
    "stderr": "..."    // present when non-empty
  }
}
```

### Captured outputs
- `stdout` / `stderr` are truncated for safety (large outputs are capped by `internal/gitutil`).
- `exit_code` is always recorded.

## How the audit log helps debugging
To reconstruct *exactly* what the tool compared and how it proceeded:
- Look for `baseline_selection_done` and `template_latest_commit` to identify the active/template commit identifiers used for tree comparisons.
- Look for `patch_repo_commits` to capture the two temporary commits used to generate `consolidated.patch`.
- Use the `command` events to see every git command and its result.

