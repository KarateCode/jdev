package main

import (
	"fmt"
	"os/exec"
	"regexp"
	"strings"

	tea "github.com/charmbracelet/bubbletea"
)

// ---------------------------------------------------------------------------
// Startup search: -search <query> opens straight into search results, and
// -here does the same for the EP/EST key in the current git branch
// (e.g. feature/EP-1234-desc). If the search finds nothing, jdev falls back
// to the normal filter list and says why.
// ---------------------------------------------------------------------------

// The key must not be glued to a preceding letter, so "STEP-12" is not EP-12.
var branchKeyRe = regexp.MustCompile(`(?i)(?:^|[^A-Za-z])(EP|EST)-(\d+)`)

// keyFromBranch returns the first EP/EST key in a branch name, upper-cased.
func keyFromBranch(branch string) (string, bool) {
	m := branchKeyRe.FindStringSubmatch(branch)
	if m == nil {
		return "", false
	}
	return strings.ToUpper(m[1]) + "-" + m[2], true
}

func currentBranch() (string, error) {
	out, err := exec.Command("git", "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return "", fmt.Errorf("-here: not in a git repository")
	}
	branch := strings.TrimSpace(string(out))
	if branch == "HEAD" {
		return "", fmt.Errorf("-here: detached HEAD, no branch to read")
	}
	return branch, nil
}

// hereKey finds the ticket key for the branch checked out in the current
// directory.
func hereKey() (string, error) {
	branch, err := currentBranch()
	if err != nil {
		return "", err
	}
	key, ok := keyFromBranch(branch)
	if !ok {
		return "", fmt.Errorf("-here: no EP/EST key in branch %q", branch)
	}
	return key, nil
}

// withStartupSearch makes the model open on the results of q instead of
// the filter list.
func (m model) withStartupSearch(q string) model {
	m.searchPending = q
	m.startupSearch = true
	return m
}

// withStartupStatus shows text once the first list has loaded.
func (m model) withStartupStatus(text string) model {
	m.deferredStatus = text
	return m
}

// fallBackToFilter loads the filter list after a startup search came up
// empty, carrying the reason over to show once the list arrives.
func (m model) fallBackToFilter(reason string) (tea.Model, tea.Cmd) {
	m.startupSearch = false
	m.deferredStatus = reason
	m.loading = true
	return m, tea.Batch(m.spinner.Tick, fetchIssues(m.filter))
}
