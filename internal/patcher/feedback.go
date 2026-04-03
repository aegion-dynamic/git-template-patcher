package patcher

import (
	"fmt"
	"os"

	"github.com/aegion-dynamic/git-template-patcher/internal/tui"
	"golang.org/x/term"
)

type Feedback interface {
	StepStart(stepID string)
	StepDone(stepID string)
	StepError(stepID string, err error)
	ProgressInit(stepID string, total int)
	ProgressAdvance(stepID string, delta int)
	FinalMessage(message string)
	Close() error
}

type noopFeedback struct{}

func (noopFeedback) StepStart(string)            {}
func (noopFeedback) StepDone(string)             {}
func (noopFeedback) StepError(string, error)     {}
func (noopFeedback) ProgressInit(string, int)    {}
func (noopFeedback) ProgressAdvance(string, int) {}
func (noopFeedback) FinalMessage(message string) { fmt.Println(message) }
func (noopFeedback) Close() error                { return nil }

type tuiFeedback struct {
	ctrl *tui.Controller
}

func (f *tuiFeedback) StepStart(stepID string) {
	f.ctrl.Send(tui.StepStartMsg{ID: stepID})
}

func (f *tuiFeedback) StepDone(stepID string) {
	f.ctrl.Send(tui.StepDoneMsg{ID: stepID})
}

func (f *tuiFeedback) StepError(stepID string, err error) {
	f.ctrl.Send(tui.StepErrorMsg{ID: stepID, Error: err})
}

func (f *tuiFeedback) ProgressInit(stepID string, total int) {
	f.ctrl.Send(tui.ProgressInitMsg{ID: stepID, Total: total})
}

func (f *tuiFeedback) ProgressAdvance(stepID string, delta int) {
	f.ctrl.Send(tui.ProgressAdvanceMsg{ID: stepID, Delta: delta})
}

func (f *tuiFeedback) FinalMessage(message string) {
	f.ctrl.Send(tui.FinalMessageMsg{Text: message})
}

func (f *tuiFeedback) Close() error {
	return f.ctrl.Stop()
}

func buildStepSpecs() []tui.StepSpec {
	return []tui.StepSpec{
		{ID: "validate_active_repo", Label: "validate_active_repo", Spinner: true},
		{ID: "baseline_selection", Label: "baseline_selection", Spinner: true},
		{ID: "template_resolution", Label: "template_resolution", Spinner: true},
		{ID: "template_latest_commit", Label: "template_latest_commit", Spinner: true},
		{ID: "ignore_filter", Label: "ignore_filter", Spinner: true},
		{ID: "default_branch_tip", Label: "default_branch_tip", Spinner: true},
		{ID: "patch_generation", Label: "patch_generation", Spinner: true},
		{ID: "patch_repo_init", Label: "patch_repo_init", Indent: 1, Spinner: true},
		{ID: "materialize_baseline_snapshot", Label: "materialize_baseline_snapshot", Indent: 1, Progress: true},
		{ID: "commit_baseline", Label: "commit_baseline", Indent: 1, Spinner: true},
		{ID: "reset_patch_repo_for_template_snapshot", Label: "reset_patch_repo_for_template_snapshot", Indent: 1, Progress: true},
		{ID: "materialize_template_snapshot", Label: "materialize_template_snapshot", Indent: 1, Progress: true},
		{ID: "commit_template_snapshot", Label: "commit_template_snapshot", Indent: 1, Spinner: true},
		{ID: "generate_consolidated_patch", Label: "generate_consolidated_patch", Indent: 1, Spinner: true},
		{ID: "checkout_patch_branch", Label: "checkout_patch_branch", Spinner: true},
		{ID: "apply_patch", Label: "apply_patch", Spinner: true},
		{ID: "stage_changes", Label: "stage_changes", Spinner: true},
		{ID: "classify_paths_on_disk", Label: "classify_paths_on_disk", Indent: 1, Progress: true},
		{ID: "git_add_existing_paths", Label: "git_add_existing_paths", Indent: 1, Progress: true},
		{ID: "git_add_deletions", Label: "git_add_deletions", Indent: 1, Progress: true},
		{ID: "commit_patch_branch", Label: "commit_patch_branch", Spinner: true},
	}
}

func newFeedback() (Feedback, error) {
	if !term.IsTerminal(int(os.Stdout.Fd())) {
		return noopFeedback{}, nil
	}
	ctrl := tui.Start(buildStepSpecs())
	if ctrl == nil {
		return noopFeedback{}, nil
	}
	return &tuiFeedback{ctrl: ctrl}, nil
}

func runStep(f Feedback, stepID string, fn func() error) error {
	f.StepStart(stepID)
	if err := fn(); err != nil {
		f.StepError(stepID, err)
		return err
	}
	f.StepDone(stepID)
	return nil
}

func chunkCount(total int, size int) int {
	if total <= 0 || size <= 0 {
		return 0
	}
	return (total + size - 1) / size
}

func formatFinal(branchName string) string {
	return fmt.Sprintf("Created patch branch %q and applied patch without committing. Review/edit staged changes, then commit when ready.", branchName)
}
