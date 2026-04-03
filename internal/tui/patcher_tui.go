package tui

import (
	"fmt"
	"strings"
	"sync"

	"github.com/charmbracelet/bubbles/progress"
	"github.com/charmbracelet/bubbles/spinner"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type StepSpec struct {
	ID       string
	Label    string
	Indent   int
	Spinner  bool
	Progress bool
}

type StepStartMsg struct{ ID string }
type StepDoneMsg struct{ ID string }
type StepErrorMsg struct {
	ID    string
	Error error
}
type ProgressInitMsg struct {
	ID    string
	Total int
}
type ProgressAdvanceMsg struct {
	ID    string
	Delta int
}
type FinalMessageMsg struct {
	Text string
}
type quitMsg struct{}

type stepStatus int

const (
	stepPending stepStatus = iota
	stepRunning
	stepDone
	stepFailed
)

type stepState struct {
	spec     StepSpec
	status   stepStatus
	current  int
	total    int
	lastErr  string
	progress progress.Model
}

type model struct {
	steps     []stepState
	indexByID map[string]int
	spin      spinner.Model
	finalText string
}

func newModel(specs []StepSpec) model {
	s := spinner.New(spinner.WithSpinner(spinner.Dot))
	states := make([]stepState, 0, len(specs))
	index := make(map[string]int, len(specs))
	for i, spec := range specs {
		p := progress.New(progress.WithDefaultGradient())
		p.Width = 28
		states = append(states, stepState{
			spec:     spec,
			status:   stepPending,
			progress: p,
		})
		index[spec.ID] = i
	}
	return model{
		steps:     states,
		indexByID: index,
		spin:      s,
	}
}

func (m model) Init() tea.Cmd {
	return m.spin.Tick
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch v := msg.(type) {
	case spinner.TickMsg:
		next, cmd := m.spin.Update(v)
		m.spin = next
		return m, cmd
	case StepStartMsg:
		if i, ok := m.indexByID[v.ID]; ok {
			m.steps[i].status = stepRunning
			m.steps[i].lastErr = ""
		}
		return m, nil
	case StepDoneMsg:
		if i, ok := m.indexByID[v.ID]; ok {
			m.steps[i].status = stepDone
			if m.steps[i].total > 0 {
				m.steps[i].current = m.steps[i].total
			}
		}
		return m, nil
	case StepErrorMsg:
		if i, ok := m.indexByID[v.ID]; ok {
			m.steps[i].status = stepFailed
			if v.Error != nil {
				m.steps[i].lastErr = v.Error.Error()
			}
		}
		return m, nil
	case ProgressInitMsg:
		if i, ok := m.indexByID[v.ID]; ok {
			m.steps[i].total = v.Total
			m.steps[i].current = 0
		}
		return m, nil
	case ProgressAdvanceMsg:
		if i, ok := m.indexByID[v.ID]; ok {
			m.steps[i].current += v.Delta
			if m.steps[i].current < 0 {
				m.steps[i].current = 0
			}
			if m.steps[i].total > 0 && m.steps[i].current > m.steps[i].total {
				m.steps[i].current = m.steps[i].total
			}
		}
		return m, nil
	case FinalMessageMsg:
		m.finalText = v.Text
		return m, nil
	case quitMsg:
		return m, tea.Quit
	}
	return m, nil
}

func (m model) View() string {
	var b strings.Builder
	title := lipgloss.NewStyle().Bold(true).Render("git-template-patcher")
	b.WriteString(title + "\n\n")
	b.WriteString("Planned and running steps:\n")
	for _, step := range m.steps {
		pad := strings.Repeat("  ", step.spec.Indent)
		prefix := "○"
		switch step.status {
		case stepRunning:
			if step.spec.Spinner && !step.spec.Progress {
				prefix = m.spin.View()
			} else {
				prefix = "▶"
			}
		case stepDone:
			prefix = "✓"
		case stepFailed:
			prefix = "✖"
		}

		line := fmt.Sprintf("%s%s %s", pad, prefix, step.spec.Label)
		if step.spec.Progress && step.total > 0 {
			percent := float64(step.current) / float64(step.total)
			line += "\n" + pad + "  " + step.progress.ViewAs(percent)
			line += fmt.Sprintf(" %d/%d", step.current, step.total)
		}
		if step.status == stepFailed && step.lastErr != "" {
			line += "\n" + pad + "  error: " + step.lastErr
		}
		b.WriteString(line + "\n")
	}
	if m.finalText != "" {
		b.WriteString("\n" + lipgloss.NewStyle().Bold(true).Render(m.finalText) + "\n")
	}
	return b.String()
}

type Controller struct {
	prog *tea.Program
	done chan error
	once sync.Once
}

func Start(specs []StepSpec) *Controller {
	m := newModel(specs)
	p := tea.NewProgram(m)
	c := &Controller{
		prog: p,
		done: make(chan error, 1),
	}
	go func() {
		_, err := p.Run()
		c.done <- err
		close(c.done)
	}()
	return c
}

func (c *Controller) Send(msg tea.Msg) {
	if c == nil {
		return
	}
	c.prog.Send(msg)
}

func (c *Controller) Stop() error {
	if c == nil {
		return nil
	}
	c.once.Do(func() {
		c.prog.Send(quitMsg{})
	})
	return <-c.done
}
