package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/spinner"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// Jira issue structure
type Issue struct {
	Key    string `json:"key"`
	Fields struct {
		Summary  string `json:"summary"`
		Priority struct {
			Name string `json:"name"`
		} `json:"priority"`
		FixVersions []struct {
			Name string `json:"name"`
		} `json:"fixVersions"`
		IssueType struct {
			Name string `json:"name"`
		} `json:"issuetype"`
		Status struct {
			Name string `json:"name"`
		} `json:"status"`
		Subtasks []Issue `json:"subtasks"`
	} `json:"fields"`
}

// Filter types
type filterType int

const (
	filterDevReview filterType = iota
	filterAssignedToMe
	filterReleaseTasks
	filterDevSupport
)

func (f filterType) title() string {
	switch f {
	case filterDevReview:
		return "Dev Review"
	case filterAssignedToMe:
		return "Issues Assigned to Me"
	case filterReleaseTasks:
		return "Release Tasks"
	case filterDevSupport:
		return "Dev Support"
	default:
		return "Issues"
	}
}

// Model holds the application state
type model struct {
	issues        []Issue
	cursor        int
	scrollOffset  int // Index of the first visible issue
	width         int
	height        int
	err           error
	loading       bool
	spinner       spinner.Model
	showHelp      bool
	tableView     bool
	filter        filterType
	statusMsg     string
	statusSuccess bool // Render the status message as a success rather than a warning

	// Key of the issue focused when a refresh was requested, so focus can
	// be restored once the new list arrives
	refreshKey string

	// Sub-issue navigation
	parentIssue  *Issue  // Non-nil when viewing sub-issues
	parentCursor int     // Remember cursor position in parent view
	parentScroll int     // Remember scroll position in parent view
	parentIssues []Issue // Remember parent issues list for returning

	// Search ('/'). While searchQuery is set the list shows its results and
	// filter still holds the filter to return to.
	searchPrompt  bool
	searchInput   textinput.Model
	searchQuery   string
	searchPending string // query of the in-flight search, if any

	// Startup search (-search / -here). startupSearch is set until its
	// results arrive, so an empty result can fall back to the filter list.
	// deferredStatus is shown once the first filter list has loaded.
	startupSearch  bool
	deferredStatus string

	// PR-review view
	view   viewMode
	review reviewModel
}

// Styles
var (
	keyStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("14")). // Bright cyan (ANSI)
			Bold(true)

	keySelectedStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("14")).
				Bold(true).
				Background(lipgloss.Color("0"))

	summaryStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("7")). // White (ANSI)
			PaddingLeft(1)

	summarySelectedStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("15")). // Bright white (ANSI)
				PaddingLeft(1).
				Background(lipgloss.Color("0"))

	priorityStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("11")). // Bright yellow (ANSI)
			PaddingLeft(1)

	prioritySelectedStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("11")). // Bright yellow (ANSI)
				PaddingLeft(1).
				Background(lipgloss.Color("0"))

	fixVersionStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("13")). // Bright magenta (ANSI)
			PaddingLeft(1)

	fixVersionSelectedStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("13")). // Bright magenta (ANSI)
				PaddingLeft(1).
				Background(lipgloss.Color("0"))

	selectedIndicator = lipgloss.NewStyle().
				Foreground(lipgloss.Color("13")). // Bright magenta (ANSI)
				Bold(true)

	helpBoxStyle = lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(lipgloss.Color("86")).
			Padding(1, 2).
			Background(lipgloss.Color("235"))

	helpTitleStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("86")).
			Bold(true).
			MarginBottom(1)

	helpKeyStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("214")).
			Bold(true)

	helpDescStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("252"))

	// Title style
	titleStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("212")).
			Bold(true).
			MarginBottom(1)

	// Table styles
	tableHeaderStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("255")).
				Bold(true).
				BorderBottom(true).
				BorderStyle(lipgloss.NormalBorder()).
				BorderForeground(lipgloss.Color("240"))

	tableRowStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("252"))

	tableRowSelectedStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("255")).
				Background(lipgloss.Color("236"))

	tableCellKeyStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("86")).
				Bold(true)

	tableCellKeySelectedStyle = lipgloss.NewStyle().
					Foreground(lipgloss.Color("86")).
					Bold(true).
					Background(lipgloss.Color("236"))

	tableCellPriorityStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("214"))

	tableCellPrioritySelectedStyle = lipgloss.NewStyle().
					Foreground(lipgloss.Color("214")).
					Background(lipgloss.Color("236"))

	tableCellStatusStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("114")) // Green

	tableCellStatusSelectedStyle = lipgloss.NewStyle().
					Foreground(lipgloss.Color("114")).
					Background(lipgloss.Color("236"))

	tableCellFixVersionStyle = lipgloss.NewStyle().
					Foreground(lipgloss.Color("183"))

	tableCellFixVersionSelectedStyle = lipgloss.NewStyle().
						Foreground(lipgloss.Color("183")).
						Background(lipgloss.Color("236"))

	devOpsIconStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("75")) // Blue

	releaseTaskIconStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("114")) // Green

	taskIconStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("75")) // Blue

	statusMsgStyle = lipgloss.NewStyle().
			Foreground(lipgloss.Color("203")). // Red/orange for warnings
			Bold(true)

	statusMsgSuccessStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("10")). // Bright green (ANSI)
				Bold(true)

	scrollIndicatorStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("8")) // Grey (ANSI)
)

// Lines each issue occupies in the list (column) view:
// key, summary, priority, fix version, plus a blank separator
const listItemHeight = 5

// Get icon for issue type (returns icon and its visual width)
func getIssueTypeIcon(issueType string, selected bool) (string, int) {
	switch issueType {
	case "Story":
		return "📖", 2
	case "Bug":
		return "🐛", 2
	case "Sub-bug":
		return "🪲", 2
	case "DevOps":
		if selected {
			return "</>", 3
		}
		return devOpsIconStyle.Render("</>"), 3
	case "Release Task":
		if selected {
			return "↑", 1
		}
		return releaseTaskIconStyle.Render("↑"), 1
	case "Task":
		if selected {
			return "☑", 1
		}
		return taskIconStyle.Render("☑"), 1
	default:
		return issueType, len(issueType)
	}
}

// Format issue type cell with optional subtask indicator, padded to targetWidth
// Triangle indicator goes on the far right, with padding between icon and triangle
func formatTypeCell(issueType string, hasSubtasks bool, selected bool, targetWidth int) string {
	icon, iconWidth := getIssueTypeIcon(issueType, selected)

	if hasSubtasks {
		// icon + padding + triangle
		padding := targetWidth - iconWidth - 1
		if padding < 0 {
			padding = 0
		}
		return icon + strings.Repeat(" ", padding) + "▶"
	}

	// No subtasks: icon + padding
	padding := targetWidth - iconWidth
	if padding < 0 {
		padding = 0
	}
	return icon + strings.Repeat(" ", padding)
}

// Messages
type issuesMsg []Issue
type errMsg error
type viewFinishedMsg struct{ err error }
type statusMsg struct{ text string }
type clearStatusMsg struct{}
type commentEditorFinishedMsg struct {
	issueKey string
	tempFile string
	err      error
}
type subIssuesMsg struct {
	parentIssue Issue
	subIssues   []Issue
}

// Fetch issues from Jira CLI
func fetchIssues(filter filterType) tea.Cmd {
	return func() tea.Msg {
		var cmd *exec.Cmd
		switch filter {
		case filterAssignedToMe:
			// Get current user
			meCmd := exec.Command("jira", "me")
			meOutput, err := meCmd.Output()
			if err != nil {
				return errMsg(err)
			}
			me := strings.TrimSpace(string(meOutput))
			cmd = exec.Command("jira", "issue", "list", "-a"+me, "--raw")
		case filterReleaseTasks:
			cmd = exec.Command("jira", "issue", "list", "-q", "issuetype = 'Release Task' AND resolution = Unresolved", "--raw")
		case filterDevSupport:
			cmd = exec.Command("jira", "issue", "list", "-q", "project = EST AND status = 'Dev Support'", "--raw")
		default:
			cmd = exec.Command("jira", "issue", "list", "-sDev Review", "--raw")
		}

		output, err := cmd.Output()
		if err != nil {
			// Jira CLI returns exit code 1 when no issues are found
			// Check if this is just an empty result rather than a real error
			if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
				trimmed := strings.TrimSpace(string(output))
				if len(trimmed) == 0 || trimmed == "[]" {
					return issuesMsg([]Issue{})
				}
			}
			return errMsg(err)
		}

		var issues []Issue
		if err := json.Unmarshal(output, &issues); err != nil {
			return errMsg(err)
		}

		return issuesMsg(issues)
	}
}

// Fetch sub-issues for a parent issue
func fetchSubIssues(parentIssue Issue) tea.Cmd {
	return func() tea.Msg {
		cmd := exec.Command("jira", "issue", "list", "-P", parentIssue.Key, "--raw")
		output, err := cmd.Output()
		if err != nil {
			// Jira CLI returns exit code 1 when no issues are found
			if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
				trimmed := strings.TrimSpace(string(output))
				if len(trimmed) == 0 || trimmed == "[]" {
					return subIssuesMsg{parentIssue: parentIssue, subIssues: []Issue{}}
				}
			}
			return errMsg(err)
		}

		var issues []Issue
		if err := json.Unmarshal(output, &issues); err != nil {
			return errMsg(err)
		}

		return subIssuesMsg{parentIssue: parentIssue, subIssues: issues}
	}
}

// Commands to try, in order, to open a URL in the user's browser
func browserCommands(url string) [][]string {
	var cmds [][]string

	// $BROWSER is the user's explicit preference. It holds a colon-separated
	// list of commands, each optionally using %s as a placeholder for the URL.
	for _, entry := range strings.Split(os.Getenv("BROWSER"), ":") {
		fields := strings.Fields(entry)
		if len(fields) == 0 {
			continue
		}
		substituted := false
		for i, f := range fields {
			if strings.Contains(f, "%s") {
				fields[i] = strings.ReplaceAll(f, "%s", url)
				substituted = true
			}
		}
		if !substituted {
			fields = append(fields, url)
		}
		cmds = append(cmds, fields)
	}

	switch runtime.GOOS {
	case "darwin":
		cmds = append(cmds, []string{"open", url})
	case "windows":
		cmds = append(cmds, []string{"rundll32", "url.dll,FileProtocolHandler", url})
	default:
		cmds = append(cmds,
			[]string{"xdg-open", url},
			[]string{"gio", "open", url},
			[]string{"x-www-browser", url},
			[]string{"sensible-browser", url},
		)
	}

	return cmds
}

// Open a URL in the user's browser. Returns an error if no opener could be
// started, so the caller can report it instead of failing silently.
func openURL(url string) error {
	var tried []string
	for _, args := range browserCommands(url) {
		tried = append(tried, args[0])
		if _, err := exec.LookPath(args[0]); err != nil {
			continue
		}

		// Stdio is left nil so it goes to /dev/null: a browser writing to
		// the terminal would corrupt the TUI
		cmd := exec.Command(args[0], args[1:]...)
		if err := cmd.Start(); err != nil {
			continue
		}

		// Reap the child in the background rather than making the UI wait
		// for the browser to launch
		go cmd.Wait()
		return nil
	}

	if len(tried) == 0 {
		return fmt.Errorf("no browser opener available")
	}
	return fmt.Errorf("tried %s", strings.Join(tried, ", "))
}

// popupView runs viewCmd in a centered floating window when jdev is inside
// tmux or Rex. It returns false when neither is available, so the caller can
// fall back to suspending the TUI.
func popupView(viewCmd string) bool {
	if os.Getenv("TMUX") != "" {
		exec.Command("tmux", "display-popup", "-E", "-w", "100", "-h", "80%", "-x", "C", "-y", "C",
			"bash", "-c", viewCmd).Run()
		return true
	}
	if block := os.Getenv("REX_BLOCK"); block != "" {
		options := map[string]any{
			"command":     []string{"bash", "-c", viewCmd},
			"interactive": true,
		}
		if cwd, err := os.Getwd(); err == nil {
			options["cwd"] = cwd
		}
		args, err := json.Marshal(map[string]any{
			"bounds": []float64{0.26, 0.1, 0.48, 0.8},
			"layout": map[string]any{
				"block": map[string]any{
					"flavor":  "com.superlogical.terminal.shell",
					"options": options,
				},
			},
			"focus": true,
		})
		if err != nil {
			return false
		}
		return exec.Command("rex", "api", "call", "-s", block, "session.new_layer", string(args)).Run() == nil
	}
	return false
}

func clearStatusAfter(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg {
		return clearStatusMsg{}
	})
}

func initialModel(tableView bool, filter filterType) model {
	s := spinner.New()
	s.Spinner = spinner.Dot
	s.Style = lipgloss.NewStyle().Foreground(lipgloss.Color("205"))
	return model{
		loading:   true,
		spinner:   s,
		tableView: tableView,
		filter:    filter,
	}
}

func (m model) Init() tea.Cmd {
	if m.startupSearch {
		return tea.Batch(m.spinner.Tick, fetchSearch(m.searchPending))
	}
	return tea.Batch(m.spinner.Tick, fetchIssues(m.filter))
}

func (m model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyMsg:
		// When a PR-review view is active, route keys to it.
		if m.view != viewJira {
			return m.updateReviewKey(msg)
		}

		if m.searchPrompt {
			return m.updateSearchPrompt(msg)
		}

		// Handle help modal toggle
		if m.showHelp {
			switch msg.String() {
			case "?", "esc", "ctrl+g":
				m.showHelp = false
				return m, nil
			}
			return m, nil
		}

		switch msg.String() {
		case "?":
			m.showHelp = true
			return m, nil
		case "/":
			return m.openSearchPrompt()
		case "ctrl+c", "q":
			return m, tea.Quit
		case "up", "ctrl+p", "k":
			if m.cursor > 0 {
				m.cursor--
			}
		case "down", "ctrl+n", "j":
			if m.cursor < len(m.issues)-1 {
				m.cursor++
			}
		case "pgdown", "ctrl+d", "ctrl+f":
			m.cursor += m.visibleCount()
			if m.cursor > len(m.issues)-1 {
				m.cursor = len(m.issues) - 1
			}
		case "pgup", "ctrl+u", "ctrl+b":
			m.cursor -= m.visibleCount()
			if m.cursor < 0 {
				m.cursor = 0
			}
		case "home", "g":
			m.cursor = 0
		case "end", "G":
			m.cursor = len(m.issues) - 1
		case "t":
			// Toggle between list and table view
			m.tableView = !m.tableView
			m.ensureCursorVisible()
			return m, nil
		case "f":
			// Leaving search goes back to the filter it was opened from
			if m.searchQuery != "" {
				return m.exitSearch()
			}
			// Cycle through filters
			switch m.filter {
			case filterDevReview:
				m.filter = filterAssignedToMe
			case filterAssignedToMe:
				m.filter = filterReleaseTasks
			case filterReleaseTasks:
				m.filter = filterDevSupport
			case filterDevSupport:
				m.filter = filterDevReview
			}
			m.loading = true
			m.cursor = 0
			m.scrollOffset = 0
			m.refreshKey = ""
			return m, tea.Batch(m.spinner.Tick, fetchIssues(m.filter))
		case "r":
			// Refresh issues, remembering what was focused so it can be
			// restored (or approximated) once the new list arrives
			m.refreshKey = ""
			if len(m.issues) > 0 && m.cursor < len(m.issues) {
				m.refreshKey = m.issues[m.cursor].Key
			}
			if m.searchQuery != "" && m.parentIssue == nil {
				return m.runSearch(m.searchQuery)
			}
			m.loading = true
			return m, tea.Batch(m.spinner.Tick, fetchIssues(m.filter))
		case "v":
			// View the selected issue
			if len(m.issues) > 0 {
				key := m.issues[m.cursor].Key
				// Use custom script to show AI Analysis (if available)
				var viewCmd string
				if exePath, err := os.Executable(); err == nil {
					// Resolve symlinks to find the actual binary location
					if resolvedPath, err := filepath.EvalSymlinks(exePath); err == nil {
						exePath = resolvedPath
					}
					scriptPath := filepath.Join(filepath.Dir(exePath), "view-issue.sh")
					if _, err := os.Stat(scriptPath); err == nil {
						viewCmd = fmt.Sprintf("%s %s | less -R", scriptPath, key)
					}
				}
				if viewCmd == "" {
					viewCmd = fmt.Sprintf("jira issue view %s --comments 50", key)
				}

				if popupView(viewCmd) {
					return m, nil
				}
				// Fallback: suspend TUI and run directly
				cmd := exec.Command("bash", "-c", viewCmd)
				return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
					return viewFinishedMsg{err}
				})
			}
		case "enter":
			if len(m.issues) > 0 {
				if m.tableView {
					// In table mode, Enter views the issue (same as 'v')
					key := m.issues[m.cursor].Key
					var viewCmd string
					if exePath, err := os.Executable(); err == nil {
						if resolvedPath, err := filepath.EvalSymlinks(exePath); err == nil {
							exePath = resolvedPath
						}
						scriptPath := filepath.Join(filepath.Dir(exePath), "view-issue.sh")
						if _, err := os.Stat(scriptPath); err == nil {
							viewCmd = fmt.Sprintf("%s %s | less -R", scriptPath, key)
						}
					}
					if viewCmd == "" {
						viewCmd = fmt.Sprintf("jira issue view %s --comments 50", key)
					}

					if popupView(viewCmd) {
						return m, nil
					}
					cmd := exec.Command("bash", "-c", viewCmd)
					return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
						return viewFinishedMsg{err}
					})
				} else if os.Getenv("TMUX") != "" {
					// In column mode, open gh dash in the right tmux pane with the associated PR

					// Check if there's a pane to the right
					checkCmd := exec.Command("tmux", "display-message", "-t", "{right-of}", "-p", "#{pane_id}")
					if err := checkCmd.Run(); err != nil {
						m.setStatus("No pane to the right")
						return m, clearStatusAfter(3 * time.Second)
					}

					key := m.issues[m.cursor].Key

					// Look up PR number from GitHub using the Jira key
					prCmd := exec.Command("gh", "pr", "list",
						"-R", "appropos/envoy-web",
						"--search", key,
						"--state", "all",
						"--json", "number",
						"--limit", "1",
						"-q", ".[0].number")
					prOutput, err := prCmd.Output()
					prNumber := strings.TrimSpace(string(prOutput))
					if err != nil || prNumber == "" {
						m.setStatus(fmt.Sprintf("No PR found for %s (err=%v, out=%q)", key, err, string(prOutput)))
						return m, clearStatusAfter(5 * time.Second)
					}
					m.setSuccessStatus(fmt.Sprintf("Found PR #%s for %s", prNumber, key))

					// Build the gh dash command (zsh/bash compatible, macOS mktemp)
					ghDashCmd := fmt.Sprintf(`f=$(mktemp).yml && echo "prSections: [{title: 'PR #%s', filters: 'is:pr %s'}]" > "$f" && gh dash -c "$f"`, prNumber, prNumber)

					// Send Ctrl+C first to close any existing gh dash, then send the command
					exec.Command("tmux", "send-keys", "-t", "{right-of}", "C-c").Run()
					time.Sleep(100 * time.Millisecond)
					exec.Command("tmux", "send-keys", "-t", "{right-of}", ghDashCmd, "C-m").Run()
					exec.Command("tmux", "select-pane", "-R").Run()
					return m, nil
				}
			}
		case "m":
			// Move the selected issue
			if len(m.issues) > 0 {
				key := m.issues[m.cursor].Key
				cmd := exec.Command("jira", "issue", "move", key)
				return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
					return viewFinishedMsg{err}
				})
			}
		case "o":
			// Open the selected issue in browser
			if len(m.issues) > 0 {
				key := m.issues[m.cursor].Key
				var url string
				if m.filter == filterDevSupport {
					url = fmt.Sprintf("https://envoyplatform.atlassian.net/jira/software/c/projects/EST/boards/36?selectedIssue=%s", key)
				} else {
					url = fmt.Sprintf("https://envoyplatform.atlassian.net/jira/software/c/projects/EP/boards/35?selectedIssue=%s", key)
				}
				if err := openURL(url); err != nil {
					m.setStatus(fmt.Sprintf("Couldn't open browser: %v", err))
				} else {
					m.setSuccessStatus(fmt.Sprintf("Opened %s in browser", key))
				}
				return m, clearStatusAfter(3 * time.Second)
			}
		case "a":
			// Open PR-review view: find open PRs in envoy-web for this EP key
			if len(m.issues) > 0 {
				key := m.issues[m.cursor].Key
				m.view = viewPRPicker
				m.review = reviewModel{phase: phaseLoading, issueKey: key}
				return m, tea.Batch(m.spinner.Tick, fetchPRs(key))
			}
		case "c":
			// Add comment to the selected issue
			if len(m.issues) > 0 {
				key := m.issues[m.cursor].Key
				// Create temp file for comment
				tempFile := fmt.Sprintf("/tmp/jira-comment-%s.txt", key)
				os.WriteFile(tempFile, []byte(""), 0644)

				// Get editor from environment, default to vi
				editor := os.Getenv("EDITOR")
				if editor == "" {
					editor = "vi"
				}

				// Open editor
				cmd := exec.Command(editor, tempFile)
				return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
					return commentEditorFinishedMsg{issueKey: key, tempFile: tempFile, err: err}
				})
			}
		case "s", "right":
			// Drill into sub-issues of the selected issue
			if len(m.issues) > 0 && m.parentIssue == nil {
				issue := m.issues[m.cursor]
				// Store current state for returning
				m.parentIssues = m.issues
				m.parentCursor = m.cursor
				m.parentScroll = m.scrollOffset
				m.parentIssue = &issue
				m.loading = true
				m.cursor = 0
				m.scrollOffset = 0
				return m, tea.Batch(m.spinner.Tick, fetchSubIssues(issue))
			}
		case "esc", "ctrl+g", "u", "left":
			// Return to parent view if we're in sub-issue view
			if m.parentIssue != nil {
				m.issues = m.parentIssues
				m.cursor = m.parentCursor
				m.scrollOffset = m.parentScroll
				m.parentIssue = nil
				m.parentIssues = nil
				m.parentCursor = 0
				m.parentScroll = 0
				m.ensureCursorVisible()
				return m, nil
			}
			if m.searchQuery != "" {
				return m.exitSearch()
			}
		}

	case searchResultsMsg:
		return m.handleSearchResults(msg)

	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height

	case prsMsg:
		if msg.err != nil {
			m.view = viewJira
			m.setStatus(fmt.Sprintf("Couldn't list PRs for %s: %v", m.review.issueKey, msg.err))
			return m, clearStatusAfter(4 * time.Second)
		}
		if len(msg.prs) == 0 {
			m.view = viewJira
			m.setStatus(fmt.Sprintf("No open PRs found for %s", m.review.issueKey))
			return m, clearStatusAfter(3 * time.Second)
		}
		m.review.prs = msg.prs
		m.review.prCursor = 0
		if len(msg.prs) == 1 {
			pr := msg.prs[0]
			m.review.pr = pr
			m.review.phase = phaseLoading
			m.view = viewPRReview
			return m, tea.Batch(m.spinner.Tick, fetchPRReview(pr))
		}
		m.review.phase = phasePicker
		m.view = viewPRPicker

	case prReviewMsg:
		if msg.err != nil {
			m.review.err = msg.err.Error()
			m.review.phase = phaseList
			return m, nil
		}
		m.review.pr = msg.pr
		m.review.items = msg.items
		m.review.cursor = 0
		m.review.scrollOffset = 0
		m.review.err = ""
		m.review.phase = phaseList

	case issuesMsg:
		refreshKey := m.refreshKey
		m.refreshKey = ""
		m.issues = msg
		m.loading = false

		// Follow the previously focused issue to its new position. If it is
		// gone from the list, stay where we were and let ensureCursorVisible
		// scroll the (new) selection back into view.
		if refreshKey != "" {
			for i, issue := range m.issues {
				if issue.Key == refreshKey {
					m.cursor = i
					break
				}
			}
		}

		if m.deferredStatus != "" {
			m.setStatus(m.deferredStatus)
			m.deferredStatus = ""
			m.ensureCursorVisible()
			return m, clearStatusAfter(5 * time.Second)
		}

	case errMsg:
		m.err = msg
		m.loading = false

	case spinner.TickMsg:
		var cmd tea.Cmd
		m.spinner, cmd = m.spinner.Update(msg)
		return m, cmd

	case viewFinishedMsg:
		// Return from viewing issue, could handle error if needed
		return m, nil

	case commentEditorFinishedMsg:
		// Editor closed, check if we should submit the comment
		defer os.Remove(msg.tempFile)

		if msg.err != nil {
			m.setStatus("Comment cancelled")
			return m, clearStatusAfter(3 * time.Second)
		}

		// Read the comment content
		content, err := os.ReadFile(msg.tempFile)
		if err != nil {
			m.setStatus("Failed to read comment")
			return m, clearStatusAfter(3 * time.Second)
		}

		// Check if comment is empty
		trimmedContent := strings.TrimSpace(string(content))
		if trimmedContent == "" {
			m.setStatus("Comment cancelled (empty)")
			return m, clearStatusAfter(3 * time.Second)
		}

		// Submit the comment
		cmd := exec.Command("jira", "issue", "comment", "add", msg.issueKey, "--template", msg.tempFile)
		if err := cmd.Run(); err != nil {
			m.setStatus(fmt.Sprintf("Failed to add comment: %v", err))
			return m, clearStatusAfter(3 * time.Second)
		}

		m.setSuccessStatus(fmt.Sprintf("Comment added to %s", msg.issueKey))
		return m, clearStatusAfter(3 * time.Second)

	case clearStatusMsg:
		// Falls through to ensureCursorVisible: losing the status rows
		// gives the list more room
		m.statusMsg = ""
		m.statusSuccess = false

	case subIssuesMsg:
		m.issues = msg.subIssues
		m.loading = false
		if len(msg.subIssues) == 0 {
			m.setStatus(fmt.Sprintf("No sub-issues found for %s", msg.parentIssue.Key))
			// Return to parent view since there are no sub-issues
			m.issues = m.parentIssues
			m.cursor = m.parentCursor
			m.scrollOffset = m.parentScroll
			m.parentIssue = nil
			m.parentIssues = nil
			m.parentCursor = 0
			m.parentScroll = 0
			m.ensureCursorVisible()
			return m, clearStatusAfter(3 * time.Second)
		}
	}

	m.ensureCursorVisible()
	return m, nil
}

func (m model) currentTitle() string {
	if m.parentIssue != nil {
		return fmt.Sprintf("Sub-issues of %s", m.parentIssue.Key)
	}
	if m.searchQuery != "" {
		return m.searchTitle()
	}
	return m.filter.title()
}

// Show a warning/failure status message
func (m *model) setStatus(text string) {
	m.statusMsg = text
	m.statusSuccess = false
}

// Show a success status message
func (m *model) setSuccessStatus(text string) {
	m.statusMsg = text
	m.statusSuccess = true
}

// Green for the happy path, red/orange for warnings and failures
func (m model) statusStyle() lipgloss.Style {
	if m.statusSuccess {
		return statusMsgSuccessStyle
	}
	return statusMsgStyle
}

// Rendered status message, including the blank row that separates it
// from the list above
func (m model) statusView() string {
	if m.statusMsg == "" {
		return ""
	}
	return "\n\n" + m.statusStyle().Render("  "+m.statusMsg)
}

// Lines consumed by the title (and table header) before the first issue
func (m model) headerHeight() int {
	h := lipgloss.Height(titleStyle.Render(m.currentTitle())) + 1
	if m.tableView {
		h += lipgloss.Height(tableHeaderStyle.Render(" "))
	}
	return h
}

// Lines each issue occupies in the current view
func (m model) itemHeight() int {
	if m.tableView {
		return 1
	}
	return listItemHeight
}

// Number of issues that fit on screen at once
func (m model) visibleCount() int {
	if m.height <= 0 {
		// Size not known yet, assume everything fits
		return len(m.issues)
	}

	footer := 1 // Scroll indicator
	if m.searchPrompt || m.statusMsg != "" {
		footer += 2 // Blank spacer row + the message or search prompt
	}

	available := m.height - m.headerHeight() - footer
	n := available / m.itemHeight()
	if n < 1 {
		n = 1
	}
	return n
}

// Index just past the last visible issue
func (m model) visibleEnd() int {
	end := m.scrollOffset + m.visibleCount()
	if end > len(m.issues) {
		end = len(m.issues)
	}
	return end
}

// Scroll the window so the cursor is always on screen
func (m *model) ensureCursorVisible() {
	if len(m.issues) == 0 {
		m.cursor = 0
		m.scrollOffset = 0
		return
	}

	if m.cursor > len(m.issues)-1 {
		m.cursor = len(m.issues) - 1
	}
	if m.cursor < 0 {
		m.cursor = 0
	}

	n := m.visibleCount()
	maxOffset := len(m.issues) - n
	if maxOffset < 0 {
		maxOffset = 0
	}
	if m.scrollOffset > maxOffset {
		m.scrollOffset = maxOffset
	}
	if m.cursor < m.scrollOffset {
		m.scrollOffset = m.cursor
	}
	if m.cursor >= m.scrollOffset+n {
		m.scrollOffset = m.cursor - n + 1
	}
	if m.scrollOffset < 0 {
		m.scrollOffset = 0
	}
}

// Footer showing position in the list, empty when everything fits on screen
func (m model) scrollIndicator() string {
	n := m.visibleCount()
	if len(m.issues) <= n {
		return ""
	}

	end := m.visibleEnd()
	parts := []string{fmt.Sprintf("%d-%d of %d", m.scrollOffset+1, end, len(m.issues))}
	if m.scrollOffset > 0 {
		parts = append([]string{fmt.Sprintf("↑ %d", m.scrollOffset)}, parts...)
	}
	if below := len(m.issues) - end; below > 0 {
		parts = append(parts, fmt.Sprintf("%d ↓", below))
	}

	return scrollIndicatorStyle.Render("  " + strings.Join(parts, "  ·  "))
}

func (m model) renderListView() string {
	var b strings.Builder

	// Title
	b.WriteString(titleStyle.Render(m.currentTitle()))
	b.WriteString("\n\n")

	for i := m.scrollOffset; i < m.visibleEnd(); i++ {
		issue := m.issues[i]
		isSelected := i == m.cursor

		// Truncate summary to fit narrow width
		summary := issue.Fields.Summary
		maxWidth := m.width - 3
		if maxWidth < 10 {
			maxWidth = 20
		}
		if len(summary) > maxWidth {
			summary = summary[:maxWidth-3] + "..."
		}

		priority := issue.Fields.Priority.Name

		// Join fix version names with ", "
		var versionNames []string
		for _, v := range issue.Fields.FixVersions {
			versionNames = append(versionNames, v.Name)
		}
		fixVersions := strings.Join(versionNames, ", ")

		if isSelected {
			// Get issue type icon (unstyled for selected rows)
			issueTypeIcon, _ := getIssueTypeIcon(issue.Fields.IssueType.Name, true)

			// Pad lines to full width for background highlight
			lineWidth := m.width
			if lineWidth < 10 {
				lineWidth = 40
			}
			keyLine := fmt.Sprintf("%-*s", lineWidth, "  "+issueTypeIcon+" "+issue.Key)
			summaryLine := fmt.Sprintf("%-*s", lineWidth, "  "+summary)
			priorityLine := fmt.Sprintf("%-*s", lineWidth, "  "+priority)
			fixVersionLine := fmt.Sprintf("%-*s", lineWidth, "  "+fixVersions)

			b.WriteString(keySelectedStyle.Render(keyLine))
			b.WriteString("\n")
			b.WriteString(summarySelectedStyle.Render(summaryLine))
			b.WriteString("\n")
			b.WriteString(prioritySelectedStyle.Render(priorityLine))
			b.WriteString("\n")
			b.WriteString(fixVersionSelectedStyle.Render(fixVersionLine))
		} else {
			// Get issue type icon (styled for non-selected rows)
			issueTypeIcon, _ := getIssueTypeIcon(issue.Fields.IssueType.Name, false)

			b.WriteString("  ")
			b.WriteString(issueTypeIcon + " ")
			b.WriteString(keyStyle.Render(issue.Key))
			b.WriteString("\n")
			b.WriteString(summaryStyle.Render("  " + summary))
			b.WriteString("\n")
			b.WriteString(priorityStyle.Render("  " + priority))
			b.WriteString("\n")
			b.WriteString(fixVersionStyle.Render("  " + fixVersions))
		}
		b.WriteString("\n\n")
	}

	return b.String()
}

func (m model) renderTableView() string {
	var b strings.Builder

	// Title (centered)
	title := titleStyle.Render(m.currentTitle())
	if m.width > 0 {
		title = lipgloss.PlaceHorizontal(m.width, lipgloss.Center, title)
	}
	b.WriteString(title)
	b.WriteString("\n\n")

	// Define column widths
	typeCol := 6
	keyCol := 12
	statusCol := 12
	priorityCol := 10
	versionCol := 15
	// Summary takes remaining space
	summaryCol := m.width - typeCol - keyCol - statusCol - priorityCol - versionCol - 7 // 7 for spacing
	if summaryCol < 20 {
		summaryCol = 20
	}

	// Header
	header := fmt.Sprintf(" %-*s %-*s %-*s %-*s %-*s %-*s",
		typeCol, "Type ",
		keyCol, "Key",
		summaryCol, "Summary",
		statusCol, "Status",
		priorityCol, "Priority",
		versionCol, "Version")
	b.WriteString(tableHeaderStyle.Render(header))
	b.WriteString("\n")

	// Rows
	for i := m.scrollOffset; i < m.visibleEnd(); i++ {
		issue := m.issues[i]
		isSelected := i == m.cursor

		// Truncate summary
		summary := issue.Fields.Summary
		if len(summary) > summaryCol {
			summary = summary[:summaryCol-3] + "..."
		}

		priority := issue.Fields.Priority.Name
		status := issue.Fields.Status.Name
		if len(status) > statusCol {
			status = status[:statusCol-3] + "..."
		}

		// Join fix version names
		var versionNames []string
		for _, v := range issue.Fields.FixVersions {
			versionNames = append(versionNames, v.Name)
		}
		fixVersions := strings.Join(versionNames, ", ")
		if len(fixVersions) > versionCol {
			fixVersions = fixVersions[:versionCol-3] + "..."
		}

		if isSelected {
			// Format type cell with subtask indicator
			hasSubtasks := len(issue.Fields.Subtasks) > 0
			issueTypeIcon := formatTypeCell(issue.Fields.IssueType.Name, hasSubtasks, true, typeCol)

			// Build selected row with background
			lineWidth := m.width
			if lineWidth < 10 {
				lineWidth = 80
			}

			typeCell := " " + issueTypeIcon
			keyCell := fmt.Sprintf("%-*s", keyCol, issue.Key)
			summaryCell := fmt.Sprintf("%-*s", summaryCol, summary)
			statusCell := fmt.Sprintf("%-*s", statusCol, status)
			priorityCell := fmt.Sprintf("%-*s", priorityCol, priority)
			versionCell := fmt.Sprintf("%-*s", versionCol, fixVersions)

			row := tableRowSelectedStyle.Render(typeCell) +
				tableCellKeySelectedStyle.Render(" "+keyCell) +
				tableRowSelectedStyle.Render(" "+summaryCell) +
				tableCellStatusSelectedStyle.Render(" "+statusCell) +
				tableCellPrioritySelectedStyle.Render(" "+priorityCell) +
				tableCellFixVersionSelectedStyle.Render(" "+versionCell)

			// Pad to full width
			rowWidth := lipgloss.Width(row)
			if rowWidth < lineWidth {
				row += tableRowSelectedStyle.Render(strings.Repeat(" ", lineWidth-rowWidth))
			}

			b.WriteString(row)
		} else {
			// Format type cell with subtask indicator
			hasSubtasks := len(issue.Fields.Subtasks) > 0
			issueTypeIcon := formatTypeCell(issue.Fields.IssueType.Name, hasSubtasks, false, typeCol)

			typeCell := " " + issueTypeIcon
			keyCell := fmt.Sprintf("%-*s", keyCol, issue.Key)
			summaryCell := fmt.Sprintf("%-*s", summaryCol, summary)
			statusCell := fmt.Sprintf("%-*s", statusCol, status)
			priorityCell := fmt.Sprintf("%-*s", priorityCol, priority)
			versionCell := fmt.Sprintf("%-*s", versionCol, fixVersions)

			row := tableRowStyle.Render(typeCell) +
				tableCellKeyStyle.Render(" "+keyCell) +
				tableRowStyle.Render(" "+summaryCell) +
				tableCellStatusStyle.Render(" "+statusCell) +
				tableCellPriorityStyle.Render(" "+priorityCell) +
				tableCellFixVersionStyle.Render(" "+versionCell)

			b.WriteString(row)
		}
		b.WriteString("\n")
	}

	return b.String()
}

func (m model) View() string {
	// PR-review views render independently of the Jira list.
	switch m.view {
	case viewPRPicker:
		return m.renderPRPicker()
	case viewPRReview:
		return m.renderReviewView()
	}

	if m.loading {
		if m.searchPending != "" {
			return m.spinner.View() + fmt.Sprintf(" Searching Jira for %q...", m.searchPending)
		}
		return m.spinner.View() + " Loading issues..."
	}

	if m.err != nil {
		return fmt.Sprintf("Error: %v\n\nPress 'r' to retry, 'q' to quit.", m.err)
	}

	if len(m.issues) == 0 {
		return fmt.Sprintf("\nNo tickets found with status '%s'.\n\n(Press 'r' to refresh, '/' to search, 'q' to quit.)", m.filter.title()) +
			m.footerView()
	}

	// Guard the render itself, so the selection is on screen even if the
	// state was changed by a path that didn't scroll
	m.ensureCursorVisible()

	var content string
	if m.tableView {
		content = m.renderTableView()
	} else {
		content = m.renderListView()
	}

	// Overlay help modal if active
	if m.showHelp {
		return m.renderHelpModal("Keyboard Shortcuts", [][2]string{
			{"j/↓/ctrl+n", "Move down"},
			{"k/↑/ctrl+p", "Move up"},
			{"ctrl+d/ctrl+u", "Page down/up"},
			{"g/G", "Top/bottom"},
			{"v/enter", "View issue"},
			{"a", "AI PR review"},
			{"s/→", "View sub-issues"},
			{"u/←/Esc", "Back to parent / leave search"},
			{"/", "Search EP/EST"},
			{"c", "Add comment"},
			{"o", "Open in browser"},
			{"m", "Move issue"},
			{"t", "Toggle view"},
			{"f", "Toggle filter / leave search"},
			{"r", "Refresh"},
			{"q/ctrl+c", "Quit"},
		})
	}

	content = strings.TrimRight(content, "\n")

	// Append scroll position if the list doesn't fit on screen
	if indicator := m.scrollIndicator(); indicator != "" {
		content += "\n" + indicator
	}

	content += m.footerView()

	return content
}

// footerView is the search prompt when it is open, otherwise the status
// message (if any)
func (m model) footerView() string {
	if m.searchPrompt {
		return m.searchPromptView()
	}
	return m.statusView()
}

// renderHelpModal draws a centered keyboard-shortcut box. Each row is a
// {keys, description} pair; columns are padded so every line has the same
// width and the background fills evenly.
func (m model) renderHelpModal(title string, rows [][2]string) string {
	bg := lipgloss.Color("235")

	titleStyle := helpTitleStyle.Background(bg)
	keyStyle := helpKeyStyle.Background(bg)
	descStyle := helpDescStyle.Background(bg)

	keyW, descW := 0, 0
	for _, r := range rows {
		keyW = max(keyW, lipgloss.Width(r[0]))
		descW = max(descW, lipgloss.Width(r[1]))
	}
	pad := func(s string, w int) string {
		return s + strings.Repeat(" ", w-lipgloss.Width(s))
	}

	footer := "Press ?, Esc, or Ctrl+g to close"
	lineW := max(keyW+2+descW+2, lipgloss.Width(footer)+2)

	lines := []string{titleStyle.Render(title), ""}
	for _, r := range rows {
		lines = append(lines, keyStyle.Render(pad(r[0], keyW))+
			descStyle.Render(pad("  "+r[1], lineW-keyW)))
	}
	lines = append(lines, "", descStyle.Render(pad(footer, lineW)))

	helpBox := helpBoxStyle.Render(strings.Join(lines, "\n"))
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, helpBox)
}

func main() {
	toggleView := flag.String("toggleview", "", "Initial view mode: 'table' or 'column'")
	filterFlag := flag.String("filter", "", "Initial filter: 'Dev Review', 'Me', 'Release Tasks', or 'Dev Support'")
	searchFlag := flag.String("search", "", "Open on search results: 'EP-123', '123', or words")
	hereFlag := flag.Bool("here", false, "Open on the EP/EST ticket named in the current git branch")
	flag.Parse()

	if *hereFlag && *searchFlag != "" {
		fmt.Fprintln(os.Stderr, "jdev: use -here or -search, not both")
		os.Exit(2)
	}

	// Determine initial view based on flag. -here defaults to table view.
	tableView := *hereFlag
	if *toggleView == "table" {
		tableView = true
	} else if *toggleView == "column" {
		tableView = false
	}

	// Determine initial filter based on flag
	filter := filterDevReview
	switch *filterFlag {
	case "Dev Review":
		filter = filterDevReview
	case "Me":
		filter = filterAssignedToMe
	case "Release Tasks":
		filter = filterReleaseTasks
	case "Dev Support":
		filter = filterDevSupport
	}

	m := initialModel(tableView, filter)
	if *hereFlag {
		if key, err := hereKey(); err != nil {
			m = m.withStartupStatus(err.Error())
		} else {
			m = m.withStartupSearch(key)
		}
	} else if q := strings.TrimSpace(*searchFlag); q != "" {
		m = m.withStartupSearch(q)
	}

	p := tea.NewProgram(m, tea.WithAltScreen())
	if _, err := p.Run(); err != nil {
		fmt.Printf("Error running program: %v\n", err)
		os.Exit(1)
	}
}
