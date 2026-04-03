package patcher

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/aegion-dynamic/git-template-patcher/internal/gitutil"
)

type RunOptions struct {
	TemplateInput string
	ActiveProject string
	Workdir       string
	BranchPrefix  string
	KeepWorkdir   bool
}

func isProbablyURL(s string) bool {
	s = strings.TrimSpace(s)
	if strings.Contains(s, "://") {
		return true
	}
	// git@github.com:org/repo.git style
	if strings.HasPrefix(s, "git@") {
		return true
	}
	// ssh://user@host/path
	if strings.HasPrefix(s, "ssh://") {
		return true
	}
	// Treat scp-like syntax "user@host:repo" as URL-ish.
	if regexp.MustCompile(`^[^@]+@[^:]+:.+`).MatchString(s) {
		return true
	}

	// Best effort: if it parses as a URL with scheme, consider it URL.
	if u, err := url.Parse(s); err == nil && u.Scheme != "" {
		return true
	}
	return false
}

func resolveAbs(path string) (string, error) {
	if path == "" {
		return "", nil
	}
	return filepath.Abs(path)
}

func ensureGitWorkTree(ctx context.Context, runner *gitutil.Runner, dir string) error {
	_, err := runner.Git(ctx, dir, "rev-parse", "--is-inside-work-tree")
	return err
}

func defaultWorkdirParent(opts RunOptions) string {
	if opts.Workdir != "" {
		return opts.Workdir
	}
	return os.TempDir()
}

func Run(ctx context.Context, opts RunOptions) error {
	if strings.TrimSpace(opts.TemplateInput) == "" {
		return fmt.Errorf("--template is required")
	}
	if strings.TrimSpace(opts.BranchPrefix) == "" {
		opts.BranchPrefix = "template-patch-"
	}
	if strings.TrimSpace(opts.ActiveProject) == "" {
		opts.ActiveProject = "."
	}
	feedback, err := newFeedback()
	if err != nil {
		return err
	}
	defer feedback.Close()

	activeAbs, err := resolveAbs(opts.ActiveProject)
	if err != nil {
		return err
	}
	// Per requirements: create patch-audit.log in the active project directory.
	auditPath := filepath.Join(activeAbs, "patch-audit.log")

	audit, err := gitutil.NewAuditLogger(auditPath, map[string]any{
		"template_input": opts.TemplateInput,
		"active_project": activeAbs,
		"workdir":        opts.Workdir,
		"keep_workdir":   opts.KeepWorkdir,
	})
	if err != nil {
		return err
	}
	defer audit.Close()

	runner := gitutil.NewRunner(10*time.Minute, audit)

	if err := runStep(feedback, "validate_active_repo", func() error {
		audit.Milestone("validate_active_repo", map[string]string{
			"active_dir": activeAbs,
		})
		if err := ensureGitWorkTree(ctx, runner, activeAbs); err != nil {
			return fmt.Errorf("active project is not a git work tree: %w", err)
		}
		return nil
	}); err != nil {
		return err
	}

	// Resolve baseline root commit.
	baselineCommit := ""
	if err := runStep(feedback, "baseline_selection", func() error {
		audit.Milestone("baseline_selection_start", nil)
		var stepErr error
		baselineCommit, stepErr = FindBaselineRootCommit(ctx, runner, activeAbs)
		if stepErr != nil {
			return stepErr
		}
		audit.Milestone("baseline_selection_done", map[string]string{"baseline_commit": baselineCommit})
		return nil
	}); err != nil {
		return err
	}

	// Resolve template repo: clone only when input is a URL.
	workdirParent := defaultWorkdirParent(opts)
	if err := os.MkdirAll(workdirParent, 0o755); err != nil {
		return err
	}

	type cleanupFn func() error
	var cleanups []cleanupFn
	addCleanup := func(fn cleanupFn) {
		cleanups = append(cleanups, fn)
	}

	templateIsURL := isProbablyURL(opts.TemplateInput)
	templateDir := ""
	if err := runStep(feedback, "template_resolution", func() error {
		audit.Milestone("template_resolution_start", map[string]string{
			"template_input": opts.TemplateInput,
			"is_url":         fmt.Sprintf("%v", templateIsURL),
		})
		if templateIsURL {
			// Clone the template to a temp directory.
			templateDir, err = os.MkdirTemp(workdirParent, "git-template-patcher-template-*")
			if err != nil {
				return err
			}
			// git clone expects a parent dir; clone into the created directory name itself.
			cloneParent := filepath.Dir(templateDir)
			cloneName := filepath.Base(templateDir)
			cloneCmdArgs := []string{"clone", "--no-tags", "--depth", "1", opts.TemplateInput, cloneName}
			// Run clone from cloneParent so --depth works as expected.
			if _, err := runner.Run(ctx, cloneParent, "git", cloneCmdArgs...); err != nil {
				return err
			}
			addCleanup(func() error {
				if opts.KeepWorkdir {
					return nil
				}
				return os.RemoveAll(templateDir)
			})
		} else {
			templateDir, err = resolveAbs(opts.TemplateInput)
			if err != nil {
				return err
			}
		}
		audit.Milestone("template_resolution_done", map[string]string{"template_dir": templateDir})
		return nil
	}); err != nil {
		return err
	}

	templateLatestCommit := ""
	if err := runStep(feedback, "template_latest_commit", func() error {
		// Validate template is a git repo (we only need HEAD tree for latest commit).
		if _, err := runner.Git(ctx, templateDir, "rev-parse", "--verify", "HEAD"); err != nil {
			return fmt.Errorf("template repository is invalid: %w", err)
		}
		var stepErr error
		templateLatestCommit, stepErr = runner.Git(ctx, templateDir, "rev-parse", "HEAD")
		if stepErr != nil {
			return stepErr
		}
		templateLatestCommit = strings.TrimSpace(templateLatestCommit)
		audit.Milestone("template_latest_commit", map[string]string{"template_latest_commit": templateLatestCommit})
		return nil
	}); err != nil {
		return err
	}

	// Enumerate tracked file paths for baseline and template latest.
	baselineEntries, err := EnumerateTree(ctx, runner, activeAbs, baselineCommit)
	if err != nil {
		return err
	}
	templateEntries, err := EnumerateTree(ctx, runner, templateDir, templateLatestCommit)
	if err != nil {
		return err
	}

	// Union candidate paths and filter by template ignore rules.
	candidateSet := make(map[string]struct{}, len(baselineEntries)+len(templateEntries))
	for p := range baselineEntries {
		candidateSet[p] = struct{}{}
	}
	for p := range templateEntries {
		candidateSet[p] = struct{}{}
	}
	candidatePaths := make([]string, 0, len(candidateSet))
	for p := range candidateSet {
		candidatePaths = append(candidatePaths, p)
	}
	sort.Strings(candidatePaths)

	var includedPaths []string
	if err := runStep(feedback, "ignore_filter", func() error {
		audit.Milestone("ignore_filter_start", map[string]string{
			"candidate_paths_count": fmt.Sprintf("%d", len(candidatePaths)),
		})
		var stepErr error
		includedPaths, stepErr = FilterNonIgnoredPaths(ctx, runner, templateDir, candidatePaths)
		if stepErr != nil {
			return stepErr
		}
		sort.Strings(includedPaths)
		audit.Milestone("ignore_filter_done", map[string]string{
			"included_paths_count": fmt.Sprintf("%d", len(includedPaths)),
		})
		return nil
	}); err != nil {
		return err
	}

	if len(includedPaths) == 0 {
		audit.Milestone("no_non_ignored_paths", map[string]string{
			"baseline_commit":        baselineCommit,
			"template_commit":        templateLatestCommit,
			"default_included_count": "0",
		})
		// Cleanup work dirs (template + patchRepo) unless requested otherwise.
		for _, fn := range cleanups {
			_ = fn()
		}
		feedback.FinalMessage("No non-ignored template changes to apply.")
		return nil
	}

	// Find default branch tip early so the generated patch is based on the
	// same tree state we're going to apply it to (no need for `--3way`).
	defaultBranch := DefaultBranch{}
	if err := runStep(feedback, "default_branch_tip", func() error {
		var stepErr error
		defaultBranch, stepErr = FindDefaultBranchTip(ctx, runner, activeAbs)
		if stepErr != nil {
			return stepErr
		}
		audit.Milestone("default_branch_tip", map[string]string{
			"default_ref":    defaultBranch.Ref,
			"default_commit": defaultBranch.Commit,
		})
		return nil
	}); err != nil {
		return err
	}

	// Enumerate tracked file paths at the default-branch commit (this is the
	// base our patch will be applied against).
	patchBaseEntries, err := EnumerateTree(ctx, runner, activeAbs, defaultBranch.Commit)
	if err != nil {
		return err
	}

	// Create patchRepo and generate consolidated patch.
	result := &PatchRepoResult{}
	if err := runStep(feedback, "patch_generation", func() error {
		audit.Milestone("patch_generation_start", nil)
		var stepErr error
		result, stepErr = CreatePatchRepoAndGeneratePatch(
			ctx,
			runner,
			feedback,
			workdirParent,
			opts.KeepWorkdir,
			activeAbs,
			templateDir,
			defaultBranch.Commit,
			templateLatestCommit,
			includedPaths,
			patchBaseEntries,
			templateEntries,
			audit,
		)
		if stepErr != nil {
			return stepErr
		}
		audit.Milestone("patch_generation_done", map[string]string{
			"patch_path":          result.PatchPath,
			"patch_repo_baseline": result.BaselineOID,
			"patch_repo_template": result.TemplateOID,
		})
		return nil
	}); err != nil {
		return err
	}

	addCleanup(func() error {
		if opts.KeepWorkdir {
			return nil
		}
		return os.RemoveAll(result.PatchRepoDir)
	})

	branchSuffix := time.Now().UTC().Format("20060102T150405Z")
	branchName := opts.BranchPrefix + branchSuffix
	branchName = strings.TrimSpace(branchName)
	branchName = strings.ReplaceAll(branchName, " ", "-")
	branchName = strings.ReplaceAll(branchName, "/", "-")

	if err := runStep(feedback, "checkout_patch_branch", func() error {
		audit.Milestone("checkout_patch_branch_start", map[string]string{
			"branch": branchName,
		})
		// Ensure the branch doesn't already exist.
		if _, err := runner.Run(ctx, activeAbs, "git", "show-ref", "--verify", "--quiet", "refs/heads/"+branchName); err == nil {
			return fmt.Errorf("patch branch already exists: %s", branchName)
		}
		if _, err := runner.Run(ctx, activeAbs, "git", "checkout", "-b", branchName, defaultBranch.Commit); err != nil {
			return err
		}
		return nil
	}); err != nil {
		return err
	}

	// Apply patch to working tree only (no 3-way, no index updates).
	// `--whitespace=fix` helps avoid hard-failures due to trailing whitespace
	// in the generated patch.
	if err := runStep(feedback, "apply_patch", func() error {
		if _, err := runner.Run(ctx, activeAbs, "git", "apply", "--whitespace=fix", result.PatchPath); err != nil {
			return fmt.Errorf("git apply failed: %w", err)
		}
		return nil
	}); err != nil {
		return err
	}

	// Stage only the paths we intended to modify.
	existingPaths := make([]string, 0, len(includedPaths))
	missingPaths := make([]string, 0)
	const chunkSize = 500
	if err := runStep(feedback, "stage_changes", func() error {
		if err := runStep(feedback, "classify_paths_on_disk", func() error {
			feedback.ProgressInit("classify_paths_on_disk", len(includedPaths))
			for _, p := range includedPaths {
				absPath := filepath.Join(activeAbs, filepath.FromSlash(p))
				if _, err := os.Lstat(absPath); err == nil {
					existingPaths = append(existingPaths, p)
				} else if os.IsNotExist(err) {
					missingPaths = append(missingPaths, p)
				} else {
					return fmt.Errorf("lstat %q: %w", absPath, err)
				}
				feedback.ProgressAdvance("classify_paths_on_disk", 1)
			}
			return nil
		}); err != nil {
			return err
		}

		if err := runStep(feedback, "git_add_existing_paths", func() error {
			feedback.ProgressInit("git_add_existing_paths", chunkCount(len(existingPaths), chunkSize))
			for i := 0; i < len(existingPaths); i += chunkSize {
				j := i + chunkSize
				if j > len(existingPaths) {
					j = len(existingPaths)
				}
				addArgs := append([]string{"add", "--"}, existingPaths[i:j]...)
				if _, err := runner.Run(ctx, activeAbs, "git", addArgs...); err != nil {
					return fmt.Errorf("git add (existing) failed: %w", err)
				}
				feedback.ProgressAdvance("git_add_existing_paths", 1)
			}
			return nil
		}); err != nil {
			return err
		}

		// Stage deletions by only updating index entries that already exist.
		// This avoids fatal pathspec errors for paths that were never tracked in
		// the branch we checked out.
		if err := runStep(feedback, "git_add_deletions", func() error {
			feedback.ProgressInit("git_add_deletions", chunkCount(len(missingPaths), chunkSize))
			for i := 0; i < len(missingPaths); i += chunkSize {
				j := i + chunkSize
				if j > len(missingPaths) {
					j = len(missingPaths)
				}
				lsArgs := append([]string{"ls-files", "--"}, missingPaths[i:j]...)
				lsOut, err := runner.Git(ctx, activeAbs, lsArgs...)
				if err != nil {
					return fmt.Errorf("git ls-files failed: %w", err)
				}
				lsOut = strings.TrimSpace(lsOut)
				if lsOut != "" {
					trackedMissing := strings.Split(lsOut, "\n")
					if len(trackedMissing) > 0 {
						addUArgs := append([]string{"add", "-u", "--"}, trackedMissing...)
						if _, err := runner.Run(ctx, activeAbs, "git", addUArgs...); err != nil {
							return fmt.Errorf("git add (deletions) failed: %w", err)
						}
					}
				}
				feedback.ProgressAdvance("git_add_deletions", 1)
			}
			return nil
		}); err != nil {
			return err
		}
		return nil
	}); err != nil {
		return err
	}

	audit.Milestone("apply_patch_done", nil)
	audit.Milestone("patch_branch_ready_uncommitted", map[string]string{
		"branch":          branchName,
		"template_commit": templateLatestCommit,
		"baseline_commit": baselineCommit,
		"index_state":     "staged_changes_present",
	})

	// Cleanup work dirs (template + patchRepo) unless requested otherwise.
	for _, fn := range cleanups {
		_ = fn()
	}

	feedback.FinalMessage(formatFinal(branchName))
	return nil
}
