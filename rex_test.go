package main

import (
	"encoding/json"
	"testing"
)

// A Rex window with sidebar | jdev | claude side by side, the jdev/claude
// pair split from the sidebar, as `rex session inspect --json` reports it.
const rexLayoutJSON = `{
  "rect": [0, 0, 1, 1],
  "split": {
    "direction": "horizontal",
    "before": {"rect": [0, 0, 0.09701492537313433, 1], "block_id": "block:sidebar"},
    "after": {
      "rect": [0.09701492537313433, 0, 0.9029850746268657, 1],
      "split": {
        "direction": "horizontal",
        "before": {"rect": [0.09701492537313433, 0, 0.45149253731343286, 1], "block_id": "block:jdev"},
        "after": {"rect": [0.5485074626865671, 0, 0.45149253731343286, 1], "block_id": "block:claude"}
      }
    }
  }
}`

func TestRexRightNeighbor(t *testing.T) {
	var root rexLayoutNode
	if err := json.Unmarshal([]byte(rexLayoutJSON), &root); err != nil {
		t.Fatal(err)
	}
	panes := root.leaves(nil)
	if len(panes) != 3 {
		t.Fatalf("got %d panes, want 3", len(panes))
	}

	cases := map[string]string{
		"block:sidebar": "block:jdev",
		"block:jdev":    "block:claude",
		"block:claude":  "",
		"block:missing": "",
	}
	for self, want := range cases {
		got, ok := rexRightNeighbor(self, panes)
		if got != want || ok != (want != "") {
			t.Errorf("rexRightNeighbor(%s) = %q, %v; want %q", self, got, ok, want)
		}
	}
}

func TestRexRightNeighborPrefersMostOverlap(t *testing.T) {
	// jdev on the left; two panes stacked on the right, the lower one
	// sharing more of jdev's height.
	panes := []rexPane{
		{"block:jdev", 0, 0.2, 0.5, 0.8},
		{"block:top", 0.5, 0, 0.5, 0.3},
		{"block:bottom", 0.5, 0.3, 0.5, 0.7},
	}
	if got, _ := rexRightNeighbor("block:jdev", panes); got != "block:bottom" {
		t.Errorf("got %q, want block:bottom", got)
	}
}
