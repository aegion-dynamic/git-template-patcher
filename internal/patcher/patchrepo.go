package patcher

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/aegion-dynamic/git-template-patcher/internal/gitutil"
)

type PatchRepoResult struct {
	PatchRepoDir string
	BaselineOID  string
	TemplateOID  string
	PatchPath    string
}

func permsFromObjectMode(objectMode string) (os.FileMode, error) {
	// objectMode is typically like "100644" or "100755"
	if len(objectMode) < 3 {
		return 0, fmt.Errorf("invalid object mode: %q", objectMode)
	}
	permPart := objectMode[len(objectMode)-3:]
	perm, err := strconv.ParseUint(permPart, 8, 32)
	if err != nil {
		return 0, fmt.Errorf("invalid object mode perm part %q: %w", permPart, err)
	}
	return os.FileMode(perm), nil
}

func materializePath(ctx context.Context, r *gitutil.Runner, srcRepoDir, srcCommit string, dstRoot string, path string, meta PathMeta) error {
	// Only handle regular blobs (including symlinks which are blobs with 120000 mode).
	if meta.Type != "blob" {
		return fmt.Errorf("unsupported tree entry type %q for %q (mode=%s)", meta.Type, path, meta.ObjectMode)
	}

	dstPath := filepath.Join(dstRoot, filepath.FromSlash(path))
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return err
	}

	// Use cat-file to preserve binary contents exactly.
	target := fmt.Sprintf("%s:%s", srcCommit, path)
	stdout, _, _, err := r.RunBytes(ctx, srcRepoDir, "git", "cat-file", "-p", target)
	if err != nil {
		return err
	}

	switch meta.ObjectMode {
	case "120000":
		// Symlink content is the link target.
		linkTarget := string(stdout)
		_ = os.RemoveAll(dstPath)
		return os.Symlink(linkTarget, dstPath)
	default:
		perm, err := permsFromObjectMode(meta.ObjectMode)
		if err != nil {
			// Fall back to non-executable for unknown modes.
			perm = 0o644
		}
		// Replace any existing file.
		_ = os.RemoveAll(dstPath)
		if err := os.WriteFile(dstPath, stdout, perm); err != nil {
			return err
		}
		// Ensure executable bit is set when required.
		if meta.ObjectMode == "100755" {
			_ = os.Chmod(dstPath, 0o755)
		}
		return nil
	}
}

func CreatePatchRepoAndGeneratePatch(
	ctx context.Context,
	r *gitutil.Runner,
	feedback Feedback,
	workdirParent string,
	keepWorkdir bool,
	activeDir string,
	templateDir string,
	baselineCommit string,
	templateLatestCommit string,
	includedPaths []string,
	baselineEntries map[string]PathMeta,
	templateEntries map[string]PathMeta,
	audit *gitutil.AuditLogger,
) (*PatchRepoResult, error) {
	_ = templateLatestCommit
	// patchRepo is created in a temp dir so we can commit the two materialized states and get a real git diff.
	var err error
	patchRepoDir := ""
	if keepWorkdir {
		patchRepoDir, err = os.MkdirTemp(workdirParent, "git-template-patcher-patchrepo-*")
	} else {
		patchRepoDir, err = os.MkdirTemp(workdirParent, "git-template-patcher-patchrepo-*")
	}
	if err != nil {
		return nil, err
	}

	// Ensure patchRepo cleanup is handled by caller (audit log depends on final patch file existing).
	patchPath := filepath.Join(patchRepoDir, "consolidated.patch")

	if err := runStep(feedback, "patch_repo_init", func() error {
		if _, err := r.Run(ctx, patchRepoDir, "git", "init"); err != nil {
			return err
		}
		// Set a local user for deterministic commits (avoids reliance on global git config).
		if _, err := r.Run(ctx, patchRepoDir, "git", "config", "user.email", "git-template-patcher@example.com"); err != nil {
			return err
		}
		if _, err := r.Run(ctx, patchRepoDir, "git", "config", "user.name", "git-template-patcher"); err != nil {
			return err
		}
		return nil
	}); err != nil {
		return nil, err
	}

	// Commit A: baseline snapshot.
	if err := runStep(feedback, "materialize_baseline_snapshot", func() error {
		total := 0
		for _, p := range includedPaths {
			if _, ok := baselineEntries[p]; ok {
				total++
			}
		}
		feedback.ProgressInit("materialize_baseline_snapshot", total)
		for _, p := range includedPaths {
			meta, ok := baselineEntries[p]
			if !ok {
				// Absent in baseline => must be absent in commit A.
				continue
			}
			if err := materializePath(ctx, r, activeDir, baselineCommit, patchRepoDir, p, meta); err != nil {
				return err
			}
			feedback.ProgressAdvance("materialize_baseline_snapshot", 1)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := runStep(feedback, "commit_baseline", func() error {
		if _, err := r.Run(ctx, patchRepoDir, "git", "add", "-A"); err != nil {
			return err
		}
		if _, err := r.Run(ctx, patchRepoDir, "git", "commit", "-m", "baseline"); err != nil {
			return err
		}
		return nil
	}); err != nil {
		return nil, err
	}
	baselineOID, err := r.Git(ctx, patchRepoDir, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}

	// Commit B: template-latest-filtered snapshot.
	// Remove all included paths from commit A working tree first.
	if err := runStep(feedback, "reset_patch_repo_for_template_snapshot", func() error {
		feedback.ProgressInit("reset_patch_repo_for_template_snapshot", len(includedPaths))
		for _, p := range includedPaths {
			dstPath := filepath.Join(patchRepoDir, filepath.FromSlash(p))
			_ = os.RemoveAll(dstPath)
			feedback.ProgressAdvance("reset_patch_repo_for_template_snapshot", 1)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := runStep(feedback, "materialize_template_snapshot", func() error {
		total := 0
		for _, p := range includedPaths {
			if _, ok := templateEntries[p]; ok {
				total++
			}
		}
		feedback.ProgressInit("materialize_template_snapshot", total)
		for _, p := range includedPaths {
			meta, ok := templateEntries[p]
			if !ok {
				// Absent in template latest => must be absent in commit B.
				continue
			}
			if err := materializePath(ctx, r, templateDir, templateLatestCommit, patchRepoDir, p, meta); err != nil {
				return err
			}
			feedback.ProgressAdvance("materialize_template_snapshot", 1)
		}
		return nil
	}); err != nil {
		return nil, err
	}
	if err := runStep(feedback, "commit_template_snapshot", func() error {
		if _, err := r.Run(ctx, patchRepoDir, "git", "add", "-A"); err != nil {
			return err
		}
		if _, err := r.Run(ctx, patchRepoDir, "git", "commit", "-m", "template-latest-filtered"); err != nil {
			return err
		}
		return nil
	}); err != nil {
		return nil, err
	}
	templateOID, err := r.Git(ctx, patchRepoDir, "rev-parse", "HEAD")
	if err != nil {
		return nil, err
	}

	if audit != nil {
		audit.Milestone("patch_repo_commits", map[string]string{
			"patch_repo_dir": patchRepoDir,
			"baseline_oid":   strings.TrimSpace(baselineOID),
			"template_oid":   strings.TrimSpace(templateOID),
		})
	}

	// Generate consolidated patch (diff between patchRepo commits).
	if err := runStep(feedback, "generate_consolidated_patch", func() error {
		patchBytes, _, _, err := r.RunBytes(ctx, patchRepoDir, "git", "diff", "--binary", baselineOID+".."+templateOID)
		if err != nil {
			return err
		}
		if err := os.WriteFile(patchPath, patchBytes, 0o644); err != nil {
			return err
		}
		return nil
	}); err != nil {
		return nil, err
	}

	return &PatchRepoResult{
		PatchRepoDir: patchRepoDir,
		BaselineOID:  strings.TrimSpace(baselineOID),
		TemplateOID:  strings.TrimSpace(templateOID),
		PatchPath:    patchPath,
	}, nil
}
