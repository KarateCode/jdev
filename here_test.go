package main

import (
	"strings"
	"testing"
)

func TestKeyFromBranch(t *testing.T) {
	cases := map[string]string{
		"feature/EP-1234-desc":     "EP-1234",
		"feature/ep-1234-desc":     "EP-1234",
		"EP-1234":                  "EP-1234",
		"bugfix/EST-99-fix-thing":  "EST-99",
		"mschneider/EP-12/EP-34":   "EP-12",
		"main":                     "",
		"feature/STEP-12-no-match": "",
		"feature/EP-no-number":     "",
	}
	for in, want := range cases {
		got, ok := keyFromBranch(in)
		if ok != (want != "") || got != want {
			t.Errorf("keyFromBranch(%q) = %q, %v; want %q", in, got, ok, want)
		}
	}
}

func TestStartupSearchShowsResults(t *testing.T) {
	m := initialModel(false, filterDevReview).withStartupSearch("EP-1234")
	m.width, m.height = 120, 30
	if !m.loading || m.searchPending != "EP-1234" {
		t.Fatalf("startup search should be loading EP-1234")
	}

	m = send(m, searchResultsMsg{query: "EP-1234", issues: makeIssues(1)})
	if m.searchQuery != "EP-1234" || m.startupSearch || m.loading {
		t.Fatalf("results not shown: query=%q startup=%v loading=%v", m.searchQuery, m.startupSearch, m.loading)
	}
}

func TestStartupSearchNoMatchFallsBackToFilter(t *testing.T) {
	m := initialModel(false, filterDevReview).withStartupSearch("EP-1234")
	m.width, m.height = 120, 30

	m = send(m, searchResultsMsg{query: "EP-1234", issues: []Issue{}})
	if !m.loading || m.searchQuery != "" || m.startupSearch {
		t.Fatalf("expected fallback to the filter list")
	}

	m = send(m, issuesMsg(makeIssues(3)))
	if len(m.issues) != 3 || !strings.Contains(m.statusMsg, "EP-1234") {
		t.Fatalf("expected filter list with reason, got %d issues, status %q", len(m.issues), m.statusMsg)
	}
}

func TestStartupStatusShownAfterListLoads(t *testing.T) {
	m := initialModel(false, filterDevReview).withStartupStatus(`-here: no EP/EST key in branch "main"`)
	m.width, m.height = 120, 30

	m = send(m, issuesMsg(makeIssues(2)))
	if !strings.Contains(m.statusMsg, `branch "main"`) {
		t.Fatalf("status = %q", m.statusMsg)
	}
}
