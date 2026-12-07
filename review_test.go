package main

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
)

func loadFixture(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile("testdata/findings.md")
	if err != nil {
		t.Fatalf("read fixture: %v", err)
	}
	return string(b)
}

func fixtureComments(body string) []ghComment {
	return []ghComment{{ID: "c1", Body: body, CreatedAt: "2026-12-03T12:00:00Z"}}
}

func TestParseReviewSingleActionableItem(t *testing.T) {
	pr := PullRequest{Number: 8169, BaseRefName: "develop", URL: "https://github.com/appropos/envoy-web/pull/8169"}
	items := parseReview(pr, fixtureComments(loadFixture(t)))

	if len(items) != 1 {
		t.Fatalf("expected exactly 1 actionable item, got %d", len(items))
	}
	it := items[0]

	if it.Severity != SevMedium {
		t.Errorf("P2 should map to Medium, got %v", it.Severity.heading())
	}
	if strings.HasPrefix(it.Title, ".") || strings.HasPrefix(it.Title, " ") {
		t.Errorf("title has leading scaffolding: %q", it.Title)
	}
	wantTitle := "When a WWW catalog row has XF dates for only some coded buy windows, the import puts the whole catalog on booking deadlines with the legacy ship windows"
	if it.Title != wantTitle {
		t.Errorf("title mismatch:\n got %q\nwant %q", it.Title, wantTitle)
	}
	if it.Location != "server/client-modules/wwwinc/lib/imports/catalog-import.js:126" {
		t.Errorf("location mismatch: %q", it.Location)
	}
	if it.Category != "Wrong money or data" {
		t.Errorf("category mismatch: %q", it.Category)
	}
	if it.ID != "f-1fee7e6fa946" {
		t.Errorf("id mismatch: %q", it.ID)
	}
	if it.Evidence == "" || !strings.Contains(it.Evidence, "buyWindowXfDate") {
		t.Errorf("evidence not extracted: %q", it.Evidence)
	}
	// Dev Acknowledged is [x] on this item -> pre-checked
	if !it.Checked {
		t.Errorf("item with [x] Dev Acknowledged should be pre-checked")
	}
	// scaffolding must not leak into body/raw
	for _, junk := range []string{"<!--", "fp-note", "ack-note", "_Notes (optional)", "False positive", "Dev Acknowledged", "</details>", "<sub>", "---"} {
		if strings.Contains(it.Body, junk) {
			t.Errorf("body contains scaffolding %q: %q", junk, it.Body)
		}
		if strings.Contains(it.Raw, junk) {
			t.Errorf("raw contains scaffolding %q: %q", junk, it.Raw)
		}
	}
	// raw handed to Claude keeps title + meta + body + evidence
	if !strings.Contains(it.Raw, wantTitle) || !strings.Contains(it.Raw, "catalog-import.js:126") {
		t.Errorf("raw missing title/location: %q", it.Raw)
	}
}

func TestParseReviewExcludesNonActionableSections(t *testing.T) {
	pr := PullRequest{Number: 8169, BaseRefName: "develop"}
	items := parseReview(pr, fixtureComments(loadFixture(t)))
	for _, it := range items {
		for _, bad := range []string{"--daemon", "can't run", "not a bug", "Fixed:"} {
			if strings.Contains(it.Title, bad) {
				t.Errorf("non-actionable item leaked in: %q", it.Title)
			}
		}
	}
	// Numbered items inside "Marked by developers" must be excluded.
	for _, it := range items {
		if strings.Contains(it.Title, "daemon") {
			t.Errorf("Marked-by-developers item not excluded: %q", it.Title)
		}
	}
}

func TestNormalizeSeverity(t *testing.T) {
	cases := map[string]Severity{
		"P1": SevHigh, "high": SevHigh, "High": SevHigh, "critical": SevHigh,
		"P2": SevMedium, "Medium": SevMedium, "moderate": SevMedium,
		"P3": SevLow, "low": SevLow, "minor": SevLow,
	}
	for in, want := range cases {
		if got := normalizeSeverity(in); got != want {
			t.Errorf("normalizeSeverity(%q)=%v want %v", in, got, want)
		}
	}
}

func TestSeverityOrdering(t *testing.T) {
	// High sorts before Medium sorts before Low.
	if !(SevHigh < SevMedium && SevMedium < SevLow) {
		t.Fatal("severity ordering broken")
	}
}

func TestMessageBodyAndPrefix(t *testing.T) {
	it := ReviewItem{Title: "T", Body: "B", Raw: "**T**\n\nB"}
	if it.messageBody() != "**T**\n\nB" {
		t.Errorf("messageBody should return raw: %q", it.messageBody())
	}
	if claudeMessagePrefix != "Is this worth fixing? (If yes, go ahead and fix it)" {
		t.Fatalf("wrong claude prefix: %q", claudeMessagePrefix)
	}
}

func TestWrapText(t *testing.T) {
	got := wrapText("the quick brown fox jumps over the lazy dog", 15)
	want := []string{"the quick brown", "fox jumps over", "the lazy dog"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("wrapText = %q, want %q", got, want)
	}

	// Bullets hang so wrapped text lines up after "- ".
	got = wrapText("- head/server/lib/x.ts:12 reads the forecast once", 20)
	for _, ln := range got[1:] {
		if !strings.HasPrefix(ln, "  ") {
			t.Errorf("bullet continuation %q should be indented", ln)
		}
	}

	// Over-long words are broken rather than overflowing.
	for _, ln := range wrapText("server/lib/b2b/forecast-helper.ts:1595", 12) {
		if len(ln) > 12 {
			t.Errorf("line %q exceeds width 12", ln)
		}
	}
}

func TestReviewLinesWrapAndKeepParagraphs(t *testing.T) {
	m := model{width: 40, height: 50, view: viewPRReview}
	m.review = reviewModel{phase: phaseList, items: []ReviewItem{{
		Title:    "A recipient's autosave that started before an admin closed the forecast can still write",
		Severity: SevMedium,
		Location: "server/lib/b2b/forecast-helper.ts:1595",
		Body:     "Once the forecast is closed the save should be refused.\n\n_Requirement 29 gap: no one can edit a closed forecast._",
	}}}

	var plain []string
	for _, ln := range m.buildReviewLines() {
		s := regexp.MustCompile("\x1b\\[[0-9;]*m").ReplaceAllString(ln.text, "")
		if w := lipgloss.Width(s); w > 40 {
			t.Errorf("line %q is %d wide, want <= 40", s, w)
		}
		plain = append(plain, strings.TrimSpace(s))
	}

	joined := strings.Join(plain, "\n")
	if !strings.Contains(joined, "refused.\n\nRequirement 29 gap:") {
		t.Errorf("paragraph break lost between body paragraphs:\n%s", joined)
	}
	if strings.Contains(joined, "…") {
		t.Errorf("body should be shown in full, not truncated:\n%s", joined)
	}
}

func TestRightNeighbor(t *testing.T) {
	self := paneGeom{id: "%6", left: 0, top: 0, width: 100, height: 56}
	panes := []paneGeom{
		self,
		{id: "%31", left: 101, top: 0, width: 99, height: 56},
		{id: "%40", left: 0, top: 57, width: 200, height: 10}, // below, not right
	}
	if got, ok := rightNeighbor(self, panes); !ok || got != "%31" {
		t.Errorf("rightNeighbor = %q, %v; want %%31", got, ok)
	}

	// Right column split in two: the one sharing more rows with us wins.
	panes = []paneGeom{
		self,
		{id: "%a", left: 101, top: 0, width: 99, height: 10},
		{id: "%b", left: 101, top: 11, width: 99, height: 45},
	}
	if got, _ := rightNeighbor(self, panes); got != "%b" {
		t.Errorf("rightNeighbor = %q, want %%b", got)
	}

	if _, ok := rightNeighbor(self, []paneGeom{self}); ok {
		t.Error("rightNeighbor found a pane when there is none")
	}
}
