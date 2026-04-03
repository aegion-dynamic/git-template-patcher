package patcher

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
	return strings.TrimSpace(string(out))
}

func writeFile(t *testing.T, path string, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatalf("writefile: %v", err)
	}
}

func initRepo(t *testing.T, dir string) {
	t.Helper()
	if out, err := exec.Command("git", "init", dir).CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v\n%s", err, string(out))
	}
	// Ensure user is set for commits.
	git(t, dir, "config", "user.email", "test@example.com")
	git(t, dir, "config", "user.name", "test")
	// Normalize branch name for default-branch detection.
	git(t, dir, "branch", "-M", "main")
}

func commitAll(t *testing.T, dir string, msg string) {
	t.Helper()
	git(t, dir, "add", "-A")
	// Allow empty commits in case a test ends up with no changes.
	cmd := exec.Command("git", "-C", dir, "commit", "-m", msg, "--allow-empty")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git commit failed: %v\n%s", err, string(out))
	}
}

func TestIgnoreFilteringAndPatchApplication(t *testing.T) {
	tmp := t.TempDir()
	templateDir := filepath.Join(tmp, "template")
	activeDir := filepath.Join(tmp, "active")

	initRepo(t, templateDir)
	initRepo(t, activeDir)

	// Template baseline commit.
	writeFile(t, filepath.Join(templateDir, ".gitignore"), "ignored.txt\n")
	writeFile(t, filepath.Join(templateDir, "a.txt"), "A1\n")
	writeFile(t, filepath.Join(templateDir, "delete_me.txt"), "D1\n")
	writeFile(t, filepath.Join(templateDir, "ignored.txt"), "I1\n")
	commitAll(t, templateDir, "baseline")

	// Template latest commit: update a.txt, delete delete_me.txt, modify ignored.txt.
	writeFile(t, filepath.Join(templateDir, "a.txt"), "A2\n")
	if err := os.Remove(filepath.Join(templateDir, "delete_me.txt")); err != nil {
		t.Fatalf("remove: %v", err)
	}
	writeFile(t, filepath.Join(templateDir, "ignored.txt"), "I2\n")
	commitAll(t, templateDir, "latest")

	// Active project baseline matches template baseline except ignored.txt differs.
	writeFile(t, filepath.Join(activeDir, ".gitignore"), "ignored.txt\n")
	writeFile(t, filepath.Join(activeDir, "a.txt"), "A1\n")
	writeFile(t, filepath.Join(activeDir, "delete_me.txt"), "D1\n")
	writeFile(t, filepath.Join(activeDir, "ignored.txt"), "IACTIVE\n")
	commitAll(t, activeDir, "baseline-active")

	if err := Run(t.Context(), RunOptions{
		TemplateInput: templateDir,
		ActiveProject: activeDir,
		Workdir:       "",
		BranchPrefix:  "template-patch-",
		KeepWorkdir:   false,
	}); err != nil {
		t.Fatalf("Run failed: %v", err)
	}

	// Validate patch branch applied changes.
	gotBranch := git(t, activeDir, "rev-parse", "--abbrev-ref", "HEAD")
	if !strings.HasPrefix(gotBranch, "template-patch-") {
		t.Fatalf("expected HEAD on template patch branch, got %q", gotBranch)
	}

	gotA := string(mustRead(t, filepath.Join(activeDir, "a.txt")))
	if gotA != "A2\n" {
		t.Fatalf("a.txt mismatch: got %q", gotA)
	}
	if _, err := os.Stat(filepath.Join(activeDir, "delete_me.txt")); err == nil {
		t.Fatalf("expected delete_me.txt to be deleted")
	}

	gotIgnored := string(mustRead(t, filepath.Join(activeDir, "ignored.txt")))
	if gotIgnored != "IACTIVE\n" {
		t.Fatalf("ignored.txt should not have been updated; got %q", gotIgnored)
	}

	// Validate audit log exists and includes command/milestone markers.
	auditBytes, err := os.ReadFile(filepath.Join(activeDir, "patch-audit.log"))
	if err != nil {
		t.Fatalf("missing patch-audit.log: %v", err)
	}
	audit := string(auditBytes)
	if !strings.Contains(audit, `"event":"milestone"`) {
		t.Fatalf("patch-audit.log missing milestone entries")
	}
	if !strings.Contains(audit, `"event":"command"`) {
		t.Fatalf("patch-audit.log missing command entries")
	}
	if !strings.Contains(audit, "baseline_selection_done") {
		t.Fatalf("patch-audit.log missing baseline selection milestone")
	}
	if !strings.Contains(audit, "template_latest_commit") {
		t.Fatalf("patch-audit.log missing template latest commit milestone")
	}
}

func mustRead(t *testing.T, path string) []byte {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return b
}
