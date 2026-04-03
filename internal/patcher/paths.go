package patcher

import (
	"context"
	"fmt"
	"strings"

	"github.com/aegion-dynamic/git-template-patcher/internal/gitutil"
)

type PathMeta struct {
	ObjectMode string // e.g. 100644, 100755, 120000
	Type       string // e.g. blob
}

// EnumerateTree returns all file paths tracked at the given commit, along with object metadata.
// Returned paths are repo-relative and match the output of `git ls-tree -r --name-only`.
func EnumerateTree(ctx context.Context, r *gitutil.Runner, repoDir, commit string) (map[string]PathMeta, error) {
	// Use a delimiter that is unlikely to appear in paths.
	format := "%(objectmode)|%(objecttype)|%(path)"
	// Some git versions only accept `--format=<value>` (not `--format <value>`).
	stdout, _, _, err := r.RunBytes(ctx, repoDir, "git", "ls-tree", "-r", "--format="+format, commit)
	if err != nil {
		return nil, err
	}

	out := string(stdout)
	out = strings.TrimSpace(out)
	entries := make(map[string]PathMeta)
	if out == "" {
		return entries, nil
	}

	for _, line := range strings.Split(out, "\n") {
		parts := strings.SplitN(line, "|", 3)
		if len(parts) != 3 {
			return nil, fmt.Errorf("unexpected ls-tree line: %q", line)
		}
		entries[parts[2]] = PathMeta{
			ObjectMode: parts[0],
			Type:       parts[1],
		}
	}
	return entries, nil
}
