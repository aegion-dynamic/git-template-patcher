package patcher

import (
	"context"
	"fmt"
	"strings"

	"github.com/aegion-dynamic/git-template-patcher/internal/gitutil"
)

func FindBaselineRootCommit(ctx context.Context, r *gitutil.Runner, activeDir string) (string, error) {
	// Root commits are commits reachable from HEAD with no parents.
	stdout, err := r.Git(ctx, activeDir, "rev-list", "--max-parents=0", "HEAD")
	if err != nil {
		return "", err
	}

	commits := strings.Fields(stdout)
	if len(commits) == 0 {
		return "", fmt.Errorf("could not determine baseline root commit")
	}
	if len(commits) > 1 {
		return "", fmt.Errorf("active project has multiple root commits (%d); cannot pick a representative baseline", len(commits))
	}
	return commits[0], nil
}

type DefaultBranch struct {
	Ref     string // e.g. refs/remotes/origin/main or refs/heads/main or HEAD
	Commit  string
	Display string // short display name for audit
}

func FindDefaultBranchTip(ctx context.Context, r *gitutil.Runner, activeDir string) (DefaultBranch, error) {
	// Prefer refs/remotes/origin/HEAD if present.
	checkRefs := []string{
		"refs/remotes/origin/HEAD",
		"refs/remotes/upstream/HEAD",
	}
	for _, ref := range checkRefs {
		rev, err := r.Git(ctx, activeDir, "symbolic-ref", "-q", ref)
		if err == nil && strings.TrimSpace(rev) != "" {
			commit, err := r.Git(ctx, activeDir, "rev-parse", strings.TrimSpace(rev))
			if err != nil {
				return DefaultBranch{}, err
			}
			return DefaultBranch{
				Ref:     strings.TrimSpace(rev),
				Commit:  strings.TrimSpace(commit),
				Display: ref,
			}, nil
		}
	}

	// Fall back to common local branch names.
	for _, ref := range []string{"refs/heads/main", "refs/heads/master"} {
		_, err := r.Run(ctx, activeDir, "git", "show-ref", "--verify", "--quiet", ref)
		if err == nil {
			commit, err := r.Git(ctx, activeDir, "rev-parse", ref)
			if err != nil {
				return DefaultBranch{}, err
			}
			return DefaultBranch{
				Ref:     ref,
				Commit:  strings.TrimSpace(commit),
				Display: ref,
			}, nil
		}
	}

	// Last resort: current HEAD.
	commit, err := r.Git(ctx, activeDir, "rev-parse", "HEAD")
	if err != nil {
		return DefaultBranch{}, err
	}
	return DefaultBranch{Ref: "HEAD", Commit: strings.TrimSpace(commit), Display: "HEAD"}, nil
}
