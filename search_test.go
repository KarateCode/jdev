package main

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
)

func TestSearchJQL(t *testing.T) {
	cases := map[string]string{
		"EP-14812":         `project in (EP, EST) AND key in (EP-14812)`,
		" est-512 ":        `project in (EP, EST) AND key in (EST-512)`,
		"14812":            `project in (EP, EST) AND key in (EP-14812, EST-14812)`,
		"forecast import":  `project in (EP, EST) AND text ~ "forecast import"`,
		`say "hi" \ there`: `project in (EP, EST) AND text ~ "say \"hi\" \\ there"`,
	}
	for in, want := range cases {
		if got := searchJQL(in); got != want {
			t.Errorf("searchJQL(%q) = %s, want %s", in, got, want)
		}
	}
}

func typeText(m model, s string) model {
	for _, r := range s {
		m = send(m, tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{r}})
	}
	return m
}

func enter() tea.KeyMsg { return tea.KeyMsg{Type: tea.KeyEnter} }
func esc() tea.KeyMsg   { return tea.KeyMsg{Type: tea.KeyEsc} }

func TestSearchPromptFlow(t *testing.T) {
	m := newTestModel(false, 5, 30)
	m.filter = filterDevSupport

	m = send(m, key("/"))
	if !m.searchPrompt {
		t.Fatal("'/' did not open the search prompt")
	}
	if !strings.Contains(m.View(), searchLabel) {
		t.Error("prompt not rendered")
	}

	// Keys go to the prompt, not the list ('f' must not cycle filters).
	m = typeText(m, "f14812")
	if m.filter != filterDevSupport || m.searchInput.Value() != "f14812" {
		t.Fatalf("typing went astray: filter=%v value=%q", m.filter, m.searchInput.Value())
	}

	// Esc cancels without searching.
	m = send(m, esc())
	if m.searchPrompt || m.loading || m.searchPending != "" {
		t.Fatal("Esc should close the prompt without searching")
	}

	m = send(m, key("/"))
	m = typeText(m, "14812")
	m = send(m, enter())
	if m.searchPrompt || !m.loading || m.searchPending != "14812" {
		t.Fatalf("Enter should start a search: prompt=%v loading=%v pending=%q",
			m.searchPrompt, m.loading, m.searchPending)
	}

	// Results replace the list and the title says what was searched.
	results := makeIssues(2)
	results[0].Key, results[1].Key = "EP-14812", "EST-14812"
	m = send(m, searchResultsMsg{query: "14812", issues: results})
	if m.loading || len(m.issues) != 2 || m.cursor != 0 {
		t.Fatalf("results not shown: loading=%v issues=%d cursor=%d", m.loading, len(m.issues), m.cursor)
	}
	if title := m.currentTitle(); title != "Search: 14812 (2 results)" {
		t.Errorf("title = %q", title)
	}

	// 'f' leaves search for the filter it was opened from.
	m = send(m, key("f"))
	if m.searchQuery != "" || m.filter != filterDevSupport || !m.loading {
		t.Errorf("'f' should return to Dev Support: query=%q filter=%v loading=%v",
			m.searchQuery, m.filter, m.loading)
	}
}

func TestSearchNoMatchesKeepsList(t *testing.T) {
	m := newTestModel(false, 5, 30)
	m.cursor = 3
	before := m.issues[3].Key

	m = send(m, key("/"))
	m = typeText(m, "zzqxjv")
	m = send(m, enter())
	m = send(m, searchResultsMsg{query: "zzqxjv", issues: []Issue{}})

	if m.searchQuery != "" || m.issues[m.cursor].Key != before {
		t.Errorf("no-match search should leave the list alone; query=%q focused=%s",
			m.searchQuery, m.issues[m.cursor].Key)
	}
	if !strings.Contains(m.statusMsg, "zzqxjv") || m.statusSuccess {
		t.Errorf("want a warning naming the query, got %q", m.statusMsg)
	}
}

func TestSearchEscLeavesAndStaleResultsIgnored(t *testing.T) {
	m := newTestModel(false, 5, 30)
	m = send(m, key("/"))
	m = typeText(m, "forecast")
	m = send(m, enter())
	m = send(m, searchResultsMsg{query: "forecast", issues: makeIssues(3)})

	m = send(m, esc())
	if m.searchQuery != "" {
		t.Error("Esc on results should leave search")
	}

	// A late reply for the abandoned search must not hijack the list.
	m = send(m, issuesMsg(makeIssues(5)))
	m = send(m, searchResultsMsg{query: "forecast", issues: makeIssues(1)})
	if len(m.issues) != 5 || m.searchQuery != "" {
		t.Errorf("stale search results replaced the list: %d issues, query=%q", len(m.issues), m.searchQuery)
	}
}

func TestSearchPromptFitsOnScreen(t *testing.T) {
	for _, tableView := range []bool{false, true} {
		m := newTestModel(tableView, 50, 20)
		m.cursor = 49
		m.ensureCursorVisible()
		m = send(m, key("/"))
		assertFits(t, m, "prompt open")
		assertCursorVisible(t, m, "prompt open")
	}
}
