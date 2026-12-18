package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

// ---------------------------------------------------------------------------
// PR-review feature: a new View inside jdev.
//
// Selecting an EP and pressing 'a' switches the TUI to this view. It finds
// open PRs in appropos/envoy-web matching the Jira key, lets you pick one,
// parses the "Envoy AI Code Review" findings into High/Medium/Low items, and
// sends the selected item to the Claude Code pane on the right via tmux or
// Rex.
// ---------------------------------------------------------------------------

const (
	claudeRepo          = "appropos/envoy-web"
	claudeTargetPane    = "{right-of}"
	claudeBufferName    = "jdev-claude"
	claudeMessagePrefix = "Is this worth fixing? (If yes, go ahead and fix it)"

	// Sentinel emitted by the AI reviewer to mark the findings comment.
	envoyFindingsSentinel = "ENVOY-AI-REVIEW-SECTION:findings"
	envoyBranchPrefix     = "ENVOY-AI-REVIEW-BRANCH:"
)

// Severity buckets (we mesh P1/P2/P3 with High/Medium/Low).
type Severity int

const (
	SevHigh Severity = iota
	SevMedium
	SevLow
)

func (s Severity) heading() string {
	switch s {
	case SevHigh:
		return "High"
	case SevMedium:
		return "Medium"
	default:
		return "Low"
	}
}

// normalizeSeverity maps reviewer vocabulary onto High/Medium/Low.
func normalizeSeverity(tok string) Severity {
	switch strings.ToLower(strings.TrimSpace(tok)) {
	case "p1", "high", "higher", "critical", "blocker", "sev1", "severe", "urgent":
		return SevHigh
	case "p2", "medium", "moderate", "med", "normal":
		return SevMedium
	case "p3", "low", "lower", "minor", "trivial", "nit":
		return SevLow
	default:
		return SevMedium
	}
}

// ReviewItem is one actionable finding.
type ReviewItem struct {
	ID       string
	Title    string
	Severity Severity
	Category string
	Location string // path:line
	Body     string // cleaned prose
	Evidence string // cleaned evidence bullets
	Raw      string // full cleaned markdown of the item
	Checked  bool   // TUI-local; pre-set from "Dev Acknowledged"
}

// messageBody is what we hand to Claude after the prefix sentence.
func (it ReviewItem) messageBody() string {
	if it.Raw != "" {
		return it.Raw
	}
	var b strings.Builder
	b.WriteString("**" + it.Title + "**\n")
	if meta := it.meta(); meta != "" {
		b.WriteString("\n" + meta + "\n")
	}
	if it.Body != "" {
		b.WriteString("\n" + it.Body + "\n")
	}
	if it.Evidence != "" {
		b.WriteString("\nEvidence:\n" + it.Evidence + "\n")
	}
	return strings.TrimSpace(b.String())
}

func (it ReviewItem) meta() string {
	var parts []string
	parts = append(parts, severityToken(it.Severity))
	if it.Category != "" {
		parts = append(parts, it.Category)
	}
	if it.Location != "" {
		parts = append(parts, "`"+it.Location+"`")
	}
	return strings.Join(parts, " · ")
}

func severityToken(s Severity) string {
	switch s {
	case SevHigh:
		return "`High`"
	case SevMedium:
		return "`Medium`"
	default:
		return "`Low`"
	}
}

// PullRequest is an open PR in envoy-web.
type PullRequest struct {
	Number      int    `json:"number"`
	Title       string `json:"title"`
	BaseRefName string `json:"baseRefName"`
	HeadRefName string `json:"headRefName"`
	URL         string `json:"url"`
	Author      string
}

// ghComment mirrors `gh pr view --json comments`.
type ghComment struct {
	ID        string `json:"id"`
	Body      string `json:"body"`
	CreatedAt string `json:"createdAt"`
	Author    struct {
		Login string `json:"login"`
	} `json:"author"`
}

// ---------------------------------------------------------------------------
// View state
// ---------------------------------------------------------------------------

// viewMode selects which top-level View the TUI renders.
type viewMode int

const (
	viewJira     viewMode = iota // default: Jira issue list
	viewPRPicker                 // pick an open PR for the selected EP
	viewPRReview                 // AI-review findings list
)

type reviewPhase int

const (
	phaseLoading reviewPhase = iota
	phasePicker
	phaseList
)

type reviewModel struct {
	phase    reviewPhase
	issueKey string

	// PR picker
	prs      []PullRequest
	prCursor int

	// Chosen PR
	pr PullRequest

	// Item list
	items        []ReviewItem
	cursor       int
	scrollOffset int // line offset within rendered list

	err string
}

// ---------------------------------------------------------------------------
// Bubble Tea messages
// ---------------------------------------------------------------------------

type prsMsg struct {
	prs []PullRequest
	err error
}

type prReviewMsg struct {
	pr    PullRequest
	items []ReviewItem
	err   error
}

// ---------------------------------------------------------------------------
// Fetching via `gh`
// ---------------------------------------------------------------------------

// fetchPRs lists OPEN PRs in envoy-web matching the Jira key. No --limit 1;
// we want to see every open PR so the user can pick (e.g. develop + v43).
func fetchPRs(issueKey string) tea.Cmd {
	return func() tea.Msg {
		out, err := exec.Command("gh", "pr", "list",
			"-R", claudeRepo,
			"--search", issueKey,
			"--state", "open",
			"--json", "number,title,baseRefName,headRefName,url,author",
			"--limit", "100",
		).Output()
		if err != nil {
			return prsMsg{err: fmt.Errorf("gh pr list: %w", err)}
		}

		var raw []struct {
			Number      int    `json:"number"`
			Title       string `json:"title"`
			BaseRefName string `json:"baseRefName"`
			HeadRefName string `json:"headRefName"`
			URL         string `json:"url"`
			Author      struct {
				Login string `json:"login"`
			} `json:"author"`
		}
		if err := json.Unmarshal(out, &raw); err != nil {
			return prsMsg{err: fmt.Errorf("parse gh pr list: %w", err)}
		}

		prs := make([]PullRequest, 0, len(raw))
		for _, r := range raw {
			prs = append(prs, PullRequest{
				Number:      r.Number,
				Title:       r.Title,
				BaseRefName: r.BaseRefName,
				HeadRefName: r.HeadRefName,
				URL:         r.URL,
				Author:      r.Author.Login,
			})
		}
		return prsMsg{prs: prs}
	}
}

// fetchPRReview fetches a single PR's comments and parses AI-review findings.
func fetchPRReview(pr PullRequest) tea.Cmd {
	return func() tea.Msg {
		out, err := exec.Command("gh", "pr", "view", strconv.Itoa(pr.Number),
			"-R", claudeRepo,
			"--json", "number,title,baseRefName,headRefName,url,comments",
		).Output()
		if err != nil {
			return prReviewMsg{pr: pr, err: fmt.Errorf("gh pr view: %w", err)}
		}

		var data struct {
			Number      int         `json:"number"`
			Title       string      `json:"title"`
			BaseRefName string      `json:"baseRefName"`
			HeadRefName string      `json:"headRefName"`
			URL         string      `json:"url"`
			Comments    []ghComment `json:"comments"`
		}
		if err := json.Unmarshal(out, &data); err != nil {
			return prReviewMsg{pr: pr, err: fmt.Errorf("parse gh pr view: %w", err)}
		}

		chosen := pr
		if data.BaseRefName != "" {
			chosen.BaseRefName = data.BaseRefName
		}
		if data.HeadRefName != "" {
			chosen.HeadRefName = data.HeadRefName
		}
		if data.Title != "" {
			chosen.Title = data.Title
		}
		if data.URL != "" {
			chosen.URL = data.URL
		}

		return prReviewMsg{pr: chosen, items: parseReview(chosen, data.Comments)}
	}
}

// ---------------------------------------------------------------------------
// Parsing the AI review
// ---------------------------------------------------------------------------

var (
	htmlCommentRe  = regexp.MustCompile(`<!--[^>]*-->`)
	itemStartRe    = regexp.MustCompile(`(?m)^\*\*(\d+)\.\s+`)
	severityRe     = regexp.MustCompile(`(?i)\x60(P1|P2|P3|High|Medium|Low|Critical|Blocker|Moderate|Minor|Severe|Urgent|Med)\x60`)
	pathRe         = regexp.MustCompile(`\x60([^\x60\n]*[/:][^\x60\n]*)\x60`)
	evidenceRe     = regexp.MustCompile(`(?is)<details>\s*<summary>\s*Evidence\s*</summary>(.*?)</details>`)
	ackRe          = regexp.MustCompile(`(?i)-\s*\[[xX]\]\s*(?:<!--[^>]*-->\s*)?\*\*Dev Acknowledged\*\*`)
	ackIDRe        = regexp.MustCompile(`<!--ack:([^>\s]+)-->`)
	fpIDRe         = regexp.MustCompile(`<!--fp:([^>\s]+)-->`)
	branchRe       = regexp.MustCompile(regexp.QuoteMeta(envoyBranchPrefix) + `([^>\s]+)`)
	checkboxLineRe = regexp.MustCompile(`(?m)^\s*-\s*\[[ xX]\].*$`)
	noteLineRe     = regexp.MustCompile(`(?m)^\s*>\s*_Notes.*$`)
	blankRunRe     = regexp.MustCompile(`\n[ \t]*(\n[ \t]*)+`)
	subRe          = regexp.MustCompile(`(?is)<sub>.*?</sub>`)
	strayTagRe     = regexp.MustCompile(`(?is)</?details>|<summary>.*?</summary>`)
)

// Sections that are NOT actionable findings; removed before parsing items.
var excludedSectionNames = []string{
	"already on develop",
	"checked and dismissed",
	"resolved since",
	"marked by developers",
}

func stripExcludedSections(s string) string {
	var out strings.Builder
	i := 0
	for i < len(s) {
		open := indexFold(s, i, "<details")
		if open < 0 {
			out.WriteString(s[i:])
			break
		}
		out.WriteString(s[i:open])

		close, next := matchDetailsClose(s, open)
		block := s[open:close]
		if !isExcludedSummary(block) {
			out.WriteString(block)
		}
		i = next
	}
	return out.String()
}

// indexFold is case-insensitive strings.Index from position from.
func indexFold(s string, from int, sub string) int {
	hay := strings.ToLower(s[from:])
	idx := strings.Index(hay, strings.ToLower(sub))
	if idx < 0 {
		return -1
	}
	return from + idx
}

// matchDetailsClose finds the matching </details> for a <details> at open,
// accounting for nested <details>. Returns block end and next scan index.
func matchDetailsClose(s string, open int) (int, int) {
	depth := 0
	i := open
	for i < len(s) {
		nextOpen := indexFold(s, i, "<details")
		nextClose := indexFold(s, i, "</details>")
		if nextClose < 0 {
			return len(s), len(s)
		}
		if nextOpen >= 0 && nextOpen < nextClose {
			depth++
			i = nextOpen + len("<details")
			continue
		}
		depth--
		i = nextClose + len("</details>")
		if depth == 0 {
			return i, i
		}
	}
	return len(s), len(s)
}

var summaryRe = regexp.MustCompile(`(?is)<summary>(.*?)</summary>`)

func isExcludedSummary(block string) bool {
	m := summaryRe.FindStringSubmatch(block)
	if m == nil {
		return false
	}
	name := strings.ToLower(htmlCommentRe.ReplaceAllString(m[1], ""))
	name = strings.TrimSpace(stripTags(name))
	for _, excl := range excludedSectionNames {
		if strings.Contains(name, excl) {
			return true
		}
	}
	return false
}

var anyTagRe = regexp.MustCompile(`<[^>]*>`)

func stripTags(s string) string {
	return anyTagRe.ReplaceAllString(s, "")
}

func cleanMarkdown(s string) string {
	s = htmlCommentRe.ReplaceAllString(s, "")
	// trim trailing blank lines
	s = strings.TrimRight(s, " \t\r\n")
	return strings.TrimLeft(s, "\n")
}

// findingsComment picks the findings comment, preferring one whose branch
// sentinel matches the PR base branch, then the most recent.
func findingsComment(pr PullRequest, comments []ghComment) (string, bool) {
	var candidates []ghComment
	for _, c := range comments {
		if strings.Contains(c.Body, envoyFindingsSentinel) {
			candidates = append(candidates, c)
		}
	}
	if len(candidates) == 0 {
		return "", false
	}

	best := candidates[0]
	bestBranchMatch := branchMatches(best.Body, pr.BaseRefName)
	for _, c := range candidates[1:] {
		bm := branchMatches(c.Body, pr.BaseRefName)
		switch {
		case bm && !bestBranchMatch:
			best, bestBranchMatch = c, true
		case bm == bestBranchMatch && c.CreatedAt > best.CreatedAt:
			best = c
		}
	}
	return best.Body, true
}

func branchMatches(body, base string) bool {
	if base == "" {
		return false
	}
	m := branchRe.FindStringSubmatch(body)
	if m == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(m[1]), base)
}

// parseReview extracts actionable High/Medium/Low items from PR comments.
func parseReview(pr PullRequest, comments []ghComment) []ReviewItem {
	body, ok := findingsComment(pr, comments)
	if !ok {
		return nil
	}

	// Drop non-actionable sections before finding numbered items.
	body = stripExcludedSections(body)

	locs := itemStartRe.FindAllStringSubmatchIndex(body, -1)
	var items []ReviewItem
	for i, loc := range locs {
		// loc: [fullStart fullEnd numStart numEnd]; match ends at loc[1].
		matchEnd := loc[1]
		rest := body[matchEnd:]

		// Title runs until the closing ** on this segment.
		titleEnd := strings.Index(rest, "**")
		if titleEnd < 0 {
			continue
		}
		title := strings.TrimSpace(rest[:titleEnd])

		// Block runs until the next numbered item or end.
		blockStart := matchEnd + titleEnd + 2
		blockEnd := len(body)
		if i+1 < len(locs) {
			blockEnd = locs[i+1][0]
		}
		block := body[blockStart:blockEnd]

		items = append(items, parseItem(pr, title, block, len(items)+1))
	}

	sort.SliceStable(items, func(a, b int) bool {
		return items[a].Severity < items[b].Severity
	})
	return items
}

func parseItem(pr PullRequest, title, block string, idx int) ReviewItem {
	it := ReviewItem{Title: cleanMarkdown(title)}

	// Split off the meta line (first non-empty line after title).
	lines := strings.Split(block, "\n")
	var contentStart int
	for contentStart < len(lines) && strings.TrimSpace(lines[contentStart]) == "" {
		contentStart++
	}
	metaLine := ""
	if contentStart < len(lines) {
		metaLine = strings.TrimSpace(lines[contentStart])
		contentStart++
	}

	// Severity token.
	if m := severityRe.FindStringSubmatch(metaLine); m != nil {
		it.Severity = normalizeSeverity(m[1])
	} else {
		it.Severity = SevMedium
	}

	// Location (path:line), skipping the severity token.
	for _, pm := range pathRe.FindAllStringSubmatch(metaLine, -1) {
		cand := strings.TrimSpace(pm[1])
		if severityRe.MatchString("`" + cand + "`") {
			continue
		}
		it.Location = cand
		break
	}

	// Category: middle `·`-separated fields that aren't severity/location.
	if parts := strings.Split(metaLine, "·"); len(parts) >= 2 {
		for _, p := range parts {
			p = strings.TrimSpace(strings.Trim(p, "`"))
			if p == "" || severityRe.MatchString("`"+p+"`") || p == it.Location {
				continue
			}
			if it.Location != "" && strings.Contains(p, it.Location) {
				continue
			}
			it.Category = p
			break
		}
	}

	// Remaining content after meta line.
	rest := strings.Join(lines[contentStart:], "\n")

	// Evidence.
	if m := evidenceRe.FindStringSubmatch(rest); m != nil {
		it.Evidence = strings.TrimSpace(htmlCommentRe.ReplaceAllString(m[1], ""))
	}

	// Pre-check: item marked "Dev Acknowledged" on GitHub.
	it.Checked = ackRe.MatchString(rest)

	// Stable id from reviewer hash, else synthesize.
	if m := ackIDRe.FindStringSubmatch(rest); m != nil {
		it.ID = m[1]
	} else if m := fpIDRe.FindStringSubmatch(rest); m != nil {
		it.ID = m[1]
	} else {
		it.ID = fmt.Sprintf("%s#%d-item-%d", pr.URL, pr.Number, idx)
	}

	// Body: prose between meta and evidence/checkboxes/divider.
	bodyPart := rest
	if loc := evidenceRe.FindStringIndex(bodyPart); loc != nil {
		bodyPart = bodyPart[:loc[0]] + bodyPart[loc[1]:]
	}
	bodyPart = checkboxLineRe.ReplaceAllString(bodyPart, "")
	bodyPart = noteLineRe.ReplaceAllString(bodyPart, "")
	bodyPart = strings.ReplaceAll(bodyPart, "\n---", "\n")
	if idx := strings.Index(bodyPart, "\n---"); idx >= 0 {
		bodyPart = bodyPart[:idx]
	}
	bodyPart = htmlCommentRe.ReplaceAllString(bodyPart, "")
	bodyPart = subRe.ReplaceAllString(bodyPart, "")
	bodyPart = strayTagRe.ReplaceAllString(bodyPart, "")
	// stop at a divider line
	if idx := strings.Index(bodyPart, "\n---"); idx >= 0 {
		bodyPart = bodyPart[:idx]
	}
	bodyPart = strings.TrimSpace(blankRunRe.ReplaceAllString(bodyPart, "\n\n"))
	bodyPart = strings.TrimSpace(strings.TrimSuffix(bodyPart, "---"))
	it.Body = bodyPart

	// Reconstruct a clean markdown body to hand to Claude.
	var b strings.Builder
	b.WriteString("**" + it.Title + "**\n")
	if meta := it.meta(); meta != "" {
		b.WriteString("\n" + meta + "\n")
	}
	if it.Body != "" {
		b.WriteString("\n" + it.Body + "\n")
	}
	if it.Evidence != "" {
		b.WriteString("\nEvidence:\n" + it.Evidence + "\n")
	}
	it.Raw = strings.TrimSpace(b.String())

	return it
}

// ---------------------------------------------------------------------------
// Sending to Claude Code (tmux; Rex is in rex.go)
// ---------------------------------------------------------------------------

func tmuxOut(args ...string) (string, error) {
	out, err := exec.Command("tmux", args...).Output()
	return strings.TrimSpace(string(out)), err
}

// paneGeom is a pane's position within its window.
type paneGeom struct {
	id                       string
	left, top, width, height int
}

// rightNeighbor picks the pane directly to the right of self: it starts one
// column past self's right edge (the border) and shares some rows with it.
// When several do, the one overlapping self the most wins.
func rightNeighbor(self paneGeom, panes []paneGeom) (string, bool) {
	best, bestOverlap := "", 0
	for _, p := range panes {
		if p.id == self.id || p.left != self.left+self.width+1 {
			continue
		}
		overlap := min(self.top+self.height, p.top+p.height) - max(self.top, p.top)
		if overlap > bestOverlap {
			best, bestOverlap = p.id, overlap
		}
	}
	return best, best != ""
}

// findRightPane returns the pane to the right of jdev's own pane. It works
// from $TMUX_PANE rather than tmux's {right-of}, which is relative to
// whatever pane is active and may not be ours.
func findRightPane() (string, error) {
	self := os.Getenv("TMUX_PANE")
	if self == "" {
		id, err := tmuxOut("display-message", "-t", claudeTargetPane, "-p", "#{pane_id}")
		if err != nil || id == "" {
			return "", fmt.Errorf("no pane to the right")
		}
		return id, nil
	}

	out, err := tmuxOut("list-panes", "-t", self,
		"-F", "#{pane_id} #{pane_left} #{pane_top} #{pane_width} #{pane_height}")
	if err != nil {
		return "", fmt.Errorf("tmux list-panes: %w", err)
	}
	var me paneGeom
	var panes []paneGeom
	for _, ln := range strings.Split(out, "\n") {
		var p paneGeom
		if _, err := fmt.Sscanf(ln, "%s %d %d %d %d", &p.id, &p.left, &p.top, &p.width, &p.height); err != nil {
			continue
		}
		if p.id == self {
			me = p
		}
		panes = append(panes, p)
	}
	if me.id == "" {
		return "", fmt.Errorf("couldn't find jdev's own tmux pane %s", self)
	}
	id, ok := rightNeighbor(me, panes)
	if !ok {
		return "", fmt.Errorf("no pane to the right")
	}
	return id, nil
}

// sendToClaude pastes the item into the pane to the right of jdev and
// submits it, using tmux or Rex, whichever jdev is running in.
func sendToClaude(item ReviewItem) error {
	msg := claudeMessagePrefix + "\n\n" + item.messageBody()

	if os.Getenv("TMUX") != "" {
		return sendToClaudeTmux(msg)
	}
	if block := os.Getenv("REX_BLOCK"); block != "" {
		return sendToClaudeRex(block, msg)
	}
	return fmt.Errorf("not running inside tmux or Rex")
}

// sendToClaudeTmux uses a named tmux buffer + bracketed paste (-p) +
// keep-LF (-r); no C-c.
func sendToClaudeTmux(msg string) error {
	// 1) Is there a pane to the right?
	paneID, err := findRightPane()
	if err != nil {
		return err
	}

	// 2) Load the paragraph into a named buffer (single argv; no quoting).
	if err := exec.Command("tmux", "set-buffer", "-b", claudeBufferName, "--", msg).Run(); err != nil {
		return fmt.Errorf("tmux set-buffer: %w", err)
	}

	// 3) Paste it: bracketed paste (-p), keep line feeds (-r), drop buffer (-d).
	if err := exec.Command("tmux", "paste-buffer",
		"-t", paneID, "-b", claudeBufferName, "-p", "-r", "-d").Run(); err != nil {
		return fmt.Errorf("tmux paste-buffer: %w", err)
	}

	// 4) Submit with a SEPARATE Enter key event (not appended to the text).
	time.Sleep(100 * time.Millisecond)
	if err := exec.Command("tmux", "send-keys", "-t", paneID, "Enter").Run(); err != nil {
		return fmt.Errorf("tmux send-keys Enter: %w", err)
	}

	return nil
}

// ---------------------------------------------------------------------------
// Key handling
// ---------------------------------------------------------------------------

func (m model) updateReviewKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	key := msg.String()

	if m.showHelp {
		switch key {
		case "?", "esc", "ctrl+g":
			m.showHelp = false
		case "ctrl+c":
			return m, tea.Quit
		}
		return m, nil
	}

	// Global exits for this view.
	switch key {
	case "?":
		m.showHelp = true
		return m, nil
	case "ctrl+c":
		return m, tea.Quit
	case "esc", "ctrl+g", "q", "u", "left", "h":
		m.view = viewJira
		m.review.err = ""
		return m, nil
	}

	switch m.view {
	case viewPRPicker:
		switch key {
		case "up", "ctrl+p", "k":
			if m.review.prCursor > 0 {
				m.review.prCursor--
			}
		case "down", "ctrl+n", "j":
			if m.review.prCursor < len(m.review.prs)-1 {
				m.review.prCursor++
			}
		case "home", "g":
			m.review.prCursor = 0
		case "end", "G":
			m.review.prCursor = len(m.review.prs) - 1
		case "enter":
			if len(m.review.prs) > 0 {
				pr := m.review.prs[m.review.prCursor]
				m.review.pr = pr
				m.review.phase = phaseLoading
				m.view = viewPRReview
				return m, tea.Batch(m.spinner.Tick, fetchPRReview(pr))
			}
		}
		return m, nil

	case viewPRReview:
		if m.review.phase != phaseList {
			return m, nil
		}
		n := len(m.review.items)
		switch key {
		case "up", "ctrl+p", "k":
			if m.review.cursor > 0 {
				m.review.cursor--
			}
		case "down", "ctrl+n", "j":
			if m.review.cursor < n-1 {
				m.review.cursor++
			}
		case "pgdown", "ctrl+d", "ctrl+f":
			m.review.cursor += 10
			if m.review.cursor > n-1 {
				m.review.cursor = n - 1
			}
		case "pgup", "ctrl+u", "ctrl+b":
			m.review.cursor -= 10
			if m.review.cursor < 0 {
				m.review.cursor = 0
			}
		case "home", "g":
			m.review.cursor = 0
		case "end", "G":
			m.review.cursor = n - 1
		case " ", "x":
			// Manual check / uncheck.
			if n > 0 {
				m.review.items[m.review.cursor].Checked = !m.review.items[m.review.cursor].Checked
			}
		case "enter":
			if n > 0 {
				item := m.review.items[m.review.cursor]
				if err := sendToClaude(item); err != nil {
					m.setStatus("claude send failed: " + err.Error())
					return m, clearStatusAfter(4 * time.Second)
				}
				m.review.items[m.review.cursor].Checked = true // auto-check on send
				m.setSuccessStatus("Sent to Claude: " + truncate(item.Title, 48))
				return m, clearStatusAfter(3 * time.Second)
			}
		}
		m.review.scrollOffset = m.reviewScroll(m.buildReviewLines())
		return m, nil
	}

	return m, nil
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n-1] + "…"
}

// ---------------------------------------------------------------------------
// Rendering
// ---------------------------------------------------------------------------

var (
	reviewTitleStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("212")).Bold(true).MarginBottom(1)
	reviewHeadingStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("11")).Bold(true)
	reviewMetaStyle    = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	reviewSelStyle     = lipgloss.NewStyle().Foreground(lipgloss.Color("15")).Background(lipgloss.Color("236")).Bold(true)
	reviewCheckStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("10"))

	// Item detail lines. Base ANSI colors only, so the terminal theme decides
	// the actual shades; none are bold, so the title row stays dominant.
	reviewLocStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("5")) // purple
	reviewCatStyle   = lipgloss.NewStyle().Foreground(lipgloss.Color("3")) // amber
	reviewLabelStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("3"))
	reviewBodyStyle  = lipgloss.NewStyle().Foreground(lipgloss.Color("7"))
	reviewNoteStyle  = reviewBodyStyle.Italic(true)
)

// bodyLabelRe matches a short lead-in label such as "Expected:" or
// "Requirement 29 gap:" at the start of a body paragraph.
var bodyLabelRe = regexp.MustCompile(`^([A-Z][A-Za-z0-9]*(?: [A-Za-z0-9]+){0,3}:)(\s|$)`)

// italicParaRe matches a paragraph wrapped in markdown underscores.
var italicParaRe = regexp.MustCompile(`^_(.+)_$`)

func (m model) renderPRPickerHelp() string {
	return m.renderHelpModal("PR Picker Shortcuts", [][2]string{
		{"j/↓/ctrl+n", "Move down"},
		{"k/↑/ctrl+p", "Move up"},
		{"g/G", "Top/bottom"},
		{"enter", "Open PR's AI review"},
		{"Esc/q/u/←/h", "Back to Jira list"},
		{"ctrl+c", "Quit"},
	})
}

func (m model) renderReviewHelp() string {
	return m.renderHelpModal("AI Review Shortcuts", [][2]string{
		{"j/↓/ctrl+n", "Move down"},
		{"k/↑/ctrl+p", "Move up"},
		{"ctrl+d/ctrl+u", "Page down/up"},
		{"g/G", "Top/bottom"},
		{"enter", "Send to Claude + check"},
		{"space/x", "Toggle checked"},
		{"Esc/q/u/←/h", "Back to Jira list"},
		{"ctrl+c", "Quit"},
	})
}

func (m model) renderPRPicker() string {
	if m.showHelp {
		return m.renderPRPickerHelp()
	}
	var b strings.Builder
	b.WriteString(reviewTitleStyle.Render(fmt.Sprintf("Open PRs for %s", m.review.issueKey)))
	b.WriteString("\n\n")

	if m.review.phase == phaseLoading {
		b.WriteString(m.spinner.View() + " Loading PRs…\n")
		return b.String() + m.statusView()
	}
	if len(m.review.prs) == 0 {
		b.WriteString("No open PRs found.\n")
		b.WriteString(reviewMetaStyle.Render("Esc to go back"))
		return b.String() + m.statusView()
	}

	for i, pr := range m.review.prs {
		marker := "  "
		if i == m.review.prCursor {
			marker = "▸ "
		}
		line := fmt.Sprintf("#%d  %s", pr.Number, pr.Title)
		sub := fmt.Sprintf("    %s ← %s", pr.BaseRefName, pr.HeadRefName)
		if pr.Author != "" {
			sub += "  ·  @" + pr.Author
		}
		if i == m.review.prCursor {
			b.WriteString(reviewSelStyle.Render(marker + line))
			b.WriteString("\n" + reviewMetaStyle.Render(sub))
		} else {
			b.WriteString(marker + line + "\n" + reviewMetaStyle.Render(sub))
		}
		b.WriteString("\n")
	}

	b.WriteString("\n" + reviewMetaStyle.Render("C-n/C-p move · Enter pick · Esc back · ? help"))
	return b.String() + m.statusView()
}

func (m model) renderReviewView() string {
	if m.showHelp {
		return m.renderReviewHelp()
	}
	var b strings.Builder
	b.WriteString(m.reviewHeader())

	if m.review.phase == phaseLoading {
		b.WriteString(m.spinner.View() + " Loading review…\n")
		return b.String() + m.statusView()
	}
	if m.review.err != "" {
		b.WriteString("Error: " + m.review.err + "\n\nEsc to go back.\n")
		return b.String() + m.statusView()
	}
	if len(m.review.items) == 0 {
		b.WriteString("No actionable AI-review findings.\n\nEsc to go back.\n")
		return b.String() + m.statusView()
	}

	lines := m.buildReviewLines()
	scroll := m.reviewScroll(lines)
	end := min(scroll+m.reviewAvail(), len(lines))
	for i := scroll; i < end; i++ {
		b.WriteString(lines[i].text)
		b.WriteString("\n")
	}

	b.WriteString("\n" + m.reviewFooter())
	return b.String() + m.statusView()
}

// reviewWidth is the usable text width of the review view.
func (m model) reviewWidth() int {
	if m.width <= 0 {
		return 80
	}
	return max(m.width, 20)
}

func (m model) reviewHeader() string {
	var b strings.Builder
	title := fmt.Sprintf("AI Review · %s #%d", m.review.pr.BaseRefName, m.review.pr.Number)
	b.WriteString(reviewTitleStyle.Render(title))
	b.WriteString("\n")
	for _, ln := range wrapText(m.review.pr.Title, m.reviewWidth()) {
		b.WriteString(reviewMetaStyle.Render(ln) + "\n")
	}
	b.WriteString("\n")
	return b.String()
}

func (m model) reviewFooter() string {
	text := fmt.Sprintf("C-n/C-p move · Enter send+check · Space/x toggle · Esc back · ? help · %d/%d",
		m.review.cursor+1, len(m.review.items))
	var out []string
	for _, ln := range wrapText(text, m.reviewWidth()) {
		out = append(out, reviewMetaStyle.Render(ln))
	}
	return strings.Join(out, "\n")
}

// reviewAvail is how many list lines fit between the header and footer.
func (m model) reviewAvail() int {
	if m.height <= 0 {
		return 1 << 30
	}
	// header + blank line before footer + footer + one line for the status toast
	used := lipgloss.Height(m.reviewHeader()) + 1 + lipgloss.Height(m.reviewFooter()) + 1
	return max(m.height-used, 1)
}

// reviewScroll returns the first visible line, adjusted from the previous
// offset so the whole selected item is on screen (or at least its top, when
// the item is taller than the window).
func (m model) reviewScroll(lines []reviewLine) int {
	avail := m.reviewAvail()
	first, last := -1, -1
	for i, ln := range lines {
		if ln.item == m.review.cursor {
			if first < 0 {
				first = i
			}
			last = i
		}
	}
	scroll := m.review.scrollOffset
	if first >= 0 {
		if last >= scroll+avail {
			scroll = last - avail + 1
		}
		if first < scroll {
			scroll = first
		}
	}
	scroll = min(scroll, len(lines)-avail)
	return max(scroll, 0)
}

type reviewLine struct {
	text string
	item int // index of item this line belongs to, or -1
}

const reviewIndent = "    "

func (m model) buildReviewLines() []reviewLine {
	var lines []reviewLine
	width := m.reviewWidth()
	lastSev := -1

	for i, it := range m.review.items {
		if int(it.Severity) != lastSev {
			if lastSev != -1 {
				lines = append(lines, reviewLine{text: "", item: -1})
			}
			lines = append(lines, reviewLine{
				text: reviewHeadingStyle.Render(it.Severity.heading()),
				item: -1,
			})
			lastSev = int(it.Severity)
		} else {
			lines = append(lines, reviewLine{text: "", item: -1})
		}

		// Title, with continuation lines hanging under the text after "▸ [ ] ".
		selected := i == m.review.cursor
		titleLines := wrapText(it.Title, width-6)
		for j, tl := range titleLines {
			var row string
			switch {
			case j > 0 && selected:
				row = reviewSelStyle.Render("      " + tl)
			case j > 0:
				row = "      " + tl
			case selected:
				row = reviewSelStyle.Render(fmt.Sprintf("▸ %s %s", boxPlain(it.Checked), tl))
			case it.Checked:
				row = "  " + reviewCheckStyle.Render("[x]") + " " + tl
			default:
				row = "  [ ] " + tl
			}
			lines = append(lines, reviewLine{text: row, item: i})
		}

		for _, ml := range renderMeta(it, width-len(reviewIndent)) {
			lines = append(lines, reviewLine{text: reviewIndent + ml, item: i})
		}

		// Full body; each source line is wrapped on its own so paragraph
		// breaks and bullet lists survive.
		if body := strings.TrimSpace(it.Body); body != "" {
			for _, src := range strings.Split(body, "\n") {
				if strings.TrimSpace(src) == "" {
					lines = append(lines, reviewLine{text: "", item: i})
					continue
				}
				for _, bl := range renderBodyLine(src, width-len(reviewIndent)) {
					lines = append(lines, reviewLine{text: reviewIndent + bl, item: i})
				}
			}
		}
	}
	return lines
}

// renderMeta draws the "path:line · category" row, each part in its own
// color. If both don't fit on one line, the category moves to the next.
func renderMeta(it ReviewItem, width int) []string {
	sep := reviewMetaStyle.Render(" · ")
	if it.Location != "" && it.Category != "" &&
		lipgloss.Width(it.Location)+3+lipgloss.Width(it.Category) <= width {
		return []string{reviewLocStyle.Render(it.Location) + sep + reviewCatStyle.Render(it.Category)}
	}

	var out []string
	if it.Location != "" {
		for _, ln := range wrapText(it.Location, width) {
			out = append(out, reviewLocStyle.Render(ln))
		}
	}
	if it.Category != "" {
		for _, ln := range wrapText(it.Category, width) {
			out = append(out, reviewCatStyle.Render(ln))
		}
	}
	return out
}

// renderBodyLine wraps and colors one source line of an item's body. A
// paragraph wrapped in _underscores_ is shown italic without them, and a
// lead-in label ("Requirement 29 gap:", "Expected:") is highlighted.
func renderBodyLine(src string, width int) []string {
	style := reviewBodyStyle
	if m := italicParaRe.FindStringSubmatch(strings.TrimSpace(src)); m != nil {
		src, style = m[1], reviewNoteStyle
	}

	wrapped := wrapText(src, width)
	out := make([]string, len(wrapped))
	for i, ln := range wrapped {
		if i == 0 {
			if m := bodyLabelRe.FindStringSubmatch(ln); m != nil {
				label := m[1]
				out[i] = reviewLabelStyle.Inherit(style).Render(label) + style.Render(ln[len(label):])
				continue
			}
		}
		out[i] = style.Render(ln)
	}
	return out
}

// wrapText word-wraps s to width display columns. Words longer than a line
// (long paths, URLs) are broken mid-word. Bullet lines ("- ", "* ") get a
// hanging indent so wrapped text lines up with the bullet's text.
func wrapText(s string, width int) []string {
	s = strings.TrimRight(s, " \t")
	lead := s[:len(s)-len(strings.TrimLeft(s, " \t"))]
	hang := lead
	if rest := s[len(lead):]; strings.HasPrefix(rest, "- ") || strings.HasPrefix(rest, "* ") {
		hang = lead + "  "
	}
	width = max(width, lipgloss.Width(hang)+10)

	words := strings.Fields(s)
	if len(words) == 0 {
		return []string{""}
	}

	var out []string
	cur := lead
	curEmpty := true
	for _, w := range words {
		ww := lipgloss.Width(w)
		sep := 1
		if curEmpty {
			sep = 0
		}
		if lipgloss.Width(cur)+sep+ww <= width {
			if !curEmpty {
				cur += " "
			}
			cur += w
			curEmpty = false
			continue
		}
		if !curEmpty {
			out = append(out, cur)
			cur, curEmpty = hang, true
		}
		// Hard-break words that can't fit on a line by themselves.
		for lipgloss.Width(cur)+lipgloss.Width(w) > width {
			room := width - lipgloss.Width(cur)
			var head []rune
			for _, r := range w {
				if lipgloss.Width(string(append(head, r))) > room {
					break
				}
				head = append(head, r)
			}
			// Prefer breaking a path just after a slash.
			if cut := strings.LastIndex(string(head), "/"); cut > 0 && cut < len(string(head))-1 {
				head = []rune(string(head)[:cut+1])
			}
			out = append(out, cur+string(head))
			w = w[len(string(head)):]
			cur = hang
		}
		cur += w
		curEmpty = w == ""
	}
	if !curEmpty {
		out = append(out, cur)
	}
	return out
}

func boxPlain(checked bool) string {
	if checked {
		return "[x]"
	}
	return "[ ]"
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}
