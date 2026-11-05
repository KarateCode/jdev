package main

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// Writes a stub executable that records the arguments it was called with
func stubBrowser(t *testing.T) (path, logPath string) {
	t.Helper()
	dir := t.TempDir()
	path = filepath.Join(dir, "stub-browser")
	logPath = filepath.Join(dir, "launched.txt")

	script := "#!/bin/sh\nprintf '%s\\n' \"$@\" > " + logPath + "\n"
	if err := os.WriteFile(path, []byte(script), 0755); err != nil {
		t.Fatalf("writing stub browser: %v", err)
	}
	return path, logPath
}

func waitForFile(t *testing.T, path string) string {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(path); err == nil {
			return strings.TrimSpace(string(b))
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("stub browser was never launched (no %s)", path)
	return ""
}

func firstCommands(url string, n int) [][]string {
	cmds := browserCommands(url)
	if len(cmds) > n {
		cmds = cmds[:n]
	}
	return cmds
}

// The original bug: on Linux the code ran "open", which only exists on macOS
func TestBrowserCommandsUsesPlatformOpener(t *testing.T) {
	t.Setenv("BROWSER", "")

	cmds := browserCommands("URL")
	if len(cmds) == 0 {
		t.Fatal("no browser commands offered")
	}

	var want string
	switch runtime.GOOS {
	case "darwin":
		want = "open"
	case "windows":
		want = "rundll32"
	default:
		want = "xdg-open"
	}

	if got := cmds[0][0]; got != want {
		t.Errorf("first opener on %s is %q, want %q", runtime.GOOS, got, want)
	}

	if runtime.GOOS != "darwin" {
		for _, c := range cmds {
			if c[0] == "open" {
				t.Errorf("macOS-only \"open\" offered on %s", runtime.GOOS)
			}
		}
	}

	// The URL must reach the opener unmangled
	last := cmds[0][len(cmds[0])-1]
	if last != "URL" {
		t.Errorf("opener got %q as its final argument, want the URL", last)
	}
}

func TestBrowserCommandsHonoursBrowserEnv(t *testing.T) {
	url := "https://example.com/x?a=1&b=2"

	t.Setenv("BROWSER", "my-browser")
	got := firstCommands(url, 1)
	want := []string{"my-browser", url}
	if len(got) == 0 || !equalArgs(got[0], want) {
		t.Errorf("BROWSER=my-browser gave %v, want %v", got, want)
	}

	// %s is substituted rather than appended
	t.Setenv("BROWSER", "my-browser --new-tab=%s")
	got = firstCommands(url, 1)
	want = []string{"my-browser", "--new-tab=" + url}
	if len(got) == 0 || !equalArgs(got[0], want) {
		t.Errorf("BROWSER with %%s gave %v, want %v", got, want)
	}

	// Colon-separated list is tried in order, before the platform defaults
	t.Setenv("BROWSER", "first:second")
	got = firstCommands(url, 2)
	if len(got) != 2 || got[0][0] != "first" || got[1][0] != "second" {
		t.Errorf("colon-separated BROWSER gave %v, want first then second", got)
	}

	// An empty or unset BROWSER must not produce a bogus empty command
	t.Setenv("BROWSER", "")
	for _, c := range browserCommands(url) {
		if len(c) == 0 || c[0] == "" {
			t.Errorf("empty BROWSER produced an empty command: %v", browserCommands(url))
		}
	}
}

func TestOpenURLLaunchesBrowser(t *testing.T) {
	stub, logPath := stubBrowser(t)
	t.Setenv("BROWSER", stub)

	url := "https://envoyplatform.atlassian.net/jira/software/c/projects/EP/boards/35?selectedIssue=EP-123"
	if err := openURL(url); err != nil {
		t.Fatalf("openURL returned %v, want success", err)
	}

	// Query string and all must survive, since we don't go via a shell
	if got := waitForFile(t, logPath); got != url {
		t.Errorf("browser received %q, want %q", got, url)
	}
}

func TestOpenURLReportsFailure(t *testing.T) {
	t.Setenv("BROWSER", "")
	t.Setenv("PATH", "")

	err := openURL("https://example.com")
	if err == nil {
		t.Fatal("openURL succeeded with no opener available, want an error")
	}
	if !strings.Contains(err.Error(), "xdg-open") && runtime.GOOS == "linux" {
		t.Errorf("error %q should say what was tried", err)
	}
}

// Pressing 'o' must give feedback either way, rather than appearing to do nothing
func TestOpenKeyReportsOutcome(t *testing.T) {
	stub, logPath := stubBrowser(t)
	t.Setenv("BROWSER", stub)

	m := newTestModel(false, 10, 40)
	m = send(m, key("o"))

	if !m.statusSuccess {
		t.Errorf("successful open gave warning status %q, want a green toast", m.statusMsg)
	}
	if !strings.Contains(m.statusMsg, m.issues[m.cursor].Key) {
		t.Errorf("status %q should name the opened issue", m.statusMsg)
	}

	opened := waitForFile(t, logPath)
	if !strings.Contains(opened, "selectedIssue="+m.issues[m.cursor].Key) {
		t.Errorf("opened %q, want a URL selecting %s", opened, m.issues[m.cursor].Key)
	}

	// Dev Support issues live on a different board
	t.Setenv("BROWSER", stub)
	ds := newTestModel(false, 10, 40)
	ds.filter = filterDevSupport
	os.Remove(logPath)
	ds = send(ds, key("o"))
	opened = waitForFile(t, logPath)
	if !strings.Contains(opened, "projects/EST/boards/36") {
		t.Errorf("Dev Support opened %q, want the EST board", opened)
	}

	// Failure path reports a warning instead of staying silent
	t.Setenv("BROWSER", "")
	t.Setenv("PATH", "")
	fm := newTestModel(false, 10, 40)
	fm = send(fm, key("o"))
	if fm.statusMsg == "" {
		t.Error("failed open produced no status message")
	}
	if fm.statusSuccess {
		t.Errorf("failed open produced a success toast: %q", fm.statusMsg)
	}
}

func equalArgs(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
