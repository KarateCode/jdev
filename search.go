package main

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/cursor"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// ---------------------------------------------------------------------------
// Search: '/' opens a prompt at the bottom of the Jira list. The results
// replace the current list (in whichever of list/table view is active), so
// every issue action works on them. 'f' or Esc returns to the filter that
// was showing before the search.
// ---------------------------------------------------------------------------

// The jira CLI scopes every query to its default project (EP) unless the
// JQL names a project itself, so searches always name both.
const searchProjects = "project in (EP, EST)"

var (
	searchKeyRe = regexp.MustCompile(`(?i)^(EP|EST)-(\d+)$`)
	searchNumRe = regexp.MustCompile(`^\d+$`)

	searchLabelStyle = lipgloss.NewStyle().
				Foreground(lipgloss.Color("14")). // Bright cyan (ANSI)
				Bold(true)
)

const searchLabel = "Search EP/EST:"

// searchJQL turns what the user typed into a query:
//
//	EP-123 / est-123  that exact ticket
//	123               EP-123 and EST-123, whichever exist
//	anything else     text search across EP and EST
func searchJQL(q string) string {
	q = strings.TrimSpace(q)
	if m := searchKeyRe.FindStringSubmatch(q); m != nil {
		return fmt.Sprintf("%s AND key in (%s-%s)", searchProjects, strings.ToUpper(m[1]), m[2])
	}
	if searchNumRe.MatchString(q) {
		return fmt.Sprintf("%s AND key in (EP-%s, EST-%s)", searchProjects, q, q)
	}
	escaped := strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(q)
	return fmt.Sprintf(`%s AND text ~ "%s"`, searchProjects, escaped)
}

type searchResultsMsg struct {
	query  string
	issues []Issue
	err    error
}

func fetchSearch(query string) tea.Cmd {
	return func() tea.Msg {
		cmd := exec.Command("jira", "issue", "list",
			"-q", searchJQL(query),
			"--order-by", "updated",
			"--raw")
		output, err := cmd.Output()
		if err != nil {
			// Jira CLI returns exit code 1 when no issues are found
			if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 {
				trimmed := strings.TrimSpace(string(output))
				if len(trimmed) == 0 || trimmed == "[]" {
					return searchResultsMsg{query: query, issues: []Issue{}}
				}
			}
			return searchResultsMsg{query: query, err: err}
		}

		var issues []Issue
		if err := json.Unmarshal(output, &issues); err != nil {
			return searchResultsMsg{query: query, err: err}
		}
		return searchResultsMsg{query: query, issues: issues}
	}
}

func (m model) openSearchPrompt() (tea.Model, tea.Cmd) {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = "EP-123, 123, or words · Enter search · Esc cancel"
	ti.CharLimit = 200
	ti.Cursor.SetMode(cursor.CursorStatic)
	if m.width > 0 {
		ti.Width = max(m.width-lipgloss.Width(searchLabel)-5, 10)
	}
	ti.Focus()

	m.searchInput = ti
	m.searchPrompt = true
	m.ensureCursorVisible()
	return m, nil
}

func (m model) updateSearchPrompt(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "ctrl+c":
		return m, tea.Quit
	case "esc", "ctrl+g":
		m.searchPrompt = false
		m.ensureCursorVisible()
		return m, nil
	case "enter":
		q := strings.TrimSpace(m.searchInput.Value())
		m.searchPrompt = false
		if q == "" {
			m.ensureCursorVisible()
			return m, nil
		}
		return m.runSearch(q)
	}

	var cmd tea.Cmd
	m.searchInput, cmd = m.searchInput.Update(msg)
	return m, cmd
}

func (m model) runSearch(q string) (tea.Model, tea.Cmd) {
	m.searchPending = q
	m.loading = true
	return m, tea.Batch(m.spinner.Tick, fetchSearch(q))
}

func (m model) handleSearchResults(msg searchResultsMsg) (tea.Model, tea.Cmd) {
	// Ignore results for a search the user has since abandoned.
	if msg.query != m.searchPending {
		return m, nil
	}
	m.searchPending = ""
	m.loading = false

	// On failure or no matches, keep whatever list was showing. A startup
	// search has no list yet, so it loads the filter list instead.
	if msg.err != nil {
		m.refreshKey = ""
		reason := fmt.Sprintf("Search failed: %v", msg.err)
		if m.startupSearch {
			return m.fallBackToFilter(reason)
		}
		m.setStatus(reason)
		m.ensureCursorVisible()
		return m, clearStatusAfter(4 * time.Second)
	}
	if len(msg.issues) == 0 {
		m.refreshKey = ""
		reason := fmt.Sprintf("No EP/EST tickets match %q", msg.query)
		if m.startupSearch {
			return m.fallBackToFilter(reason)
		}
		m.setStatus(reason)
		m.ensureCursorVisible()
		return m, clearStatusAfter(3 * time.Second)
	}
	m.startupSearch = false

	refreshing := m.searchQuery == msg.query && m.parentIssue == nil
	m.searchQuery = msg.query
	m.issues = msg.issues
	m.clearParent()

	m.cursor, m.scrollOffset = 0, 0
	if refreshing && m.refreshKey != "" {
		for i, issue := range m.issues {
			if issue.Key == m.refreshKey {
				m.cursor = i
				break
			}
		}
	}
	m.refreshKey = ""
	m.ensureCursorVisible()
	return m, nil
}

// exitSearch returns to the filter that was showing before the search.
func (m model) exitSearch() (tea.Model, tea.Cmd) {
	m.searchQuery = ""
	m.searchPending = ""
	m.clearParent()
	m.loading = true
	m.cursor = 0
	m.scrollOffset = 0
	m.refreshKey = ""
	return m, tea.Batch(m.spinner.Tick, fetchIssues(m.filter))
}

func (m *model) clearParent() {
	m.parentIssue = nil
	m.parentIssues = nil
	m.parentCursor = 0
	m.parentScroll = 0
}

func (m model) searchTitle() string {
	noun := "results"
	if len(m.issues) == 1 {
		noun = "result"
	}
	return fmt.Sprintf("Search: %s (%d %s)", m.searchQuery, len(m.issues), noun)
}

// searchPromptView renders the prompt line, including the blank row that
// separates it from the list above (same footprint as statusView).
func (m model) searchPromptView() string {
	return "\n\n  " + searchLabelStyle.Render(searchLabel) + " " + m.searchInput.View()
}
