package patcher

import (
	"bytes"
	"context"
	"sort"

	"github.com/aegion-dynamic/git-template-patcher/internal/gitutil"
)

// FilterNonIgnoredPaths returns only the paths that are NOT ignored by the template repo's ignore rules
// as of the template repo's current state (i.e. patterns from .gitignore at HEAD).
func FilterNonIgnoredPaths(ctx context.Context, r *gitutil.Runner, templateDir string, candidatePaths []string) ([]string, error) {
	paths := append([]string(nil), candidatePaths...)
	sort.Strings(paths)

	// NUL-delimit to correctly handle any odd characters in paths.
	var stdin bytes.Buffer
	for _, p := range paths {
		stdin.WriteString(p)
		stdin.WriteByte(0)
	}

	// `git check-ignore` outputs the paths that ARE ignored.
	stdout, _, exitCode, err := r.RunBytesWithStdin(ctx, templateDir, "git", stdin.Bytes(),
		"check-ignore", "-z", "--stdin",
	)
	// git check-ignore commonly exits with 1 when there are matches; parse stdout regardless.
	if err != nil && exitCode != 1 {
		return nil, err
	}

	ignoredSet := make(map[string]struct{})
	// stdout is NUL-separated; git can add a trailing NUL.
	chunks := bytes.Split(stdout, []byte{0})
	for _, c := range chunks {
		if len(c) == 0 {
			continue
		}
		ignoredSet[string(c)] = struct{}{}
	}

	// Return only non-ignored paths.
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if _, ignored := ignoredSet[p]; ignored {
			continue
		}
		out = append(out, p)
	}
	return out, nil
}
