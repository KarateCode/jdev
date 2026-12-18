package main

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// Sending to Claude Code (Rex)
//
// Rex describes a window's tiled layout as a tree of splits whose leaves are
// panes (blocks), each with a rect of [x, y, width, height] as fractions of
// the window. The pane to the right of jdev is the leaf whose left edge sits
// on jdev's right edge.
// ---------------------------------------------------------------------------

type rexLayoutNode struct {
	Rect    []float64 `json:"rect"`
	BlockID string    `json:"block_id"`
	Split   *struct {
		Before *rexLayoutNode `json:"before"`
		After  *rexLayoutNode `json:"after"`
	} `json:"split"`
}

type rexSession struct {
	Windows []struct {
		WindowID string `json:"window_id"`
		Layers   []struct {
			Kind   string         `json:"kind"`
			Layout *rexLayoutNode `json:"layout"`
		} `json:"layers"`
	} `json:"windows"`
}

// rexPane is a pane's rect within its window, as fractions of the window.
type rexPane struct {
	id              string
	left, top, w, h float64
}

// leaves collects the panes in a layout tree.
func (n *rexLayoutNode) leaves(out []rexPane) []rexPane {
	if n == nil {
		return out
	}
	if n.Split != nil {
		out = n.Split.Before.leaves(out)
		return n.Split.After.leaves(out)
	}
	if n.BlockID != "" && len(n.Rect) == 4 {
		out = append(out, rexPane{n.BlockID, n.Rect[0], n.Rect[1], n.Rect[2], n.Rect[3]})
	}
	return out
}

// rexRightNeighbor picks the pane whose left edge is self's right edge and
// that shares some height with it. When several do, the one overlapping self
// the most wins.
func rexRightNeighbor(selfID string, panes []rexPane) (string, bool) {
	var self *rexPane
	for i := range panes {
		if panes[i].id == selfID {
			self = &panes[i]
		}
	}
	if self == nil {
		return "", false
	}

	const eps = 1e-4 // rects are floats; edges match only approximately
	best, bestOverlap := "", 0.0
	for _, p := range panes {
		edge := p.left - (self.left + self.w)
		if p.id == self.id || edge < -eps || edge > eps {
			continue
		}
		overlap := min(self.top+self.h, p.top+p.h) - max(self.top, p.top)
		if overlap > eps && overlap > bestOverlap {
			best, bestOverlap = p.id, overlap
		}
	}
	return best, best != ""
}

func rexJSON(v any, args ...string) error {
	out, err := exec.Command("rex", args...).Output()
	if err != nil {
		return fmt.Errorf("rex %s: %w", args[0], err)
	}
	return json.Unmarshal(out, v)
}

// findRexRightPane returns the session holding jdev's pane and the pane to
// the right of it.
func findRexRightPane(self string) (sessionID, paneID string, err error) {
	var info struct {
		SessionID string `json:"session_id"`
		Block     struct {
			WindowID string `json:"window_id"`
		} `json:"block"`
	}
	if err := rexJSON(&info, "block", "inspect", self, "--json"); err != nil {
		return "", "", err
	}

	var sess rexSession
	if err := rexJSON(&sess, "session", "inspect", info.SessionID, "--json"); err != nil {
		return "", "", err
	}

	for _, w := range sess.Windows {
		if w.WindowID != info.Block.WindowID {
			continue
		}
		for _, layer := range w.Layers {
			if layer.Kind != "tiled" {
				continue
			}
			if id, ok := rexRightNeighbor(self, layer.Layout.leaves(nil)); ok {
				return info.SessionID, id, nil
			}
		}
	}
	return "", "", fmt.Errorf("no pane to the right")
}

// sendToClaudeRex pastes msg into the pane to the right of jdev's pane
// (self) as a single paste, so its line breaks don't submit it early, then
// presses Enter.
func sendToClaudeRex(self, msg string) error {
	sessionID, paneID, err := findRexRightPane(self)
	if err != nil {
		return err
	}

	args, err := json.Marshal(map[string]any{
		"block_id": paneID,
		"event": map[string]any{
			"type":    "paste",
			"payload": map[string]string{"text": msg},
		},
	})
	if err != nil {
		return err
	}
	if out, err := exec.Command("rex", "api", "call", "-s", sessionID, "block.event", string(args)).CombinedOutput(); err != nil {
		return fmt.Errorf("rex paste: %v %s", err, strings.TrimSpace(string(out)))
	}

	// Submit with a separate Enter key event, as with tmux.
	time.Sleep(100 * time.Millisecond)
	if err := exec.Command("rex", "send-key", "-b", paneID, "enter").Run(); err != nil {
		return fmt.Errorf("rex send-key enter: %w", err)
	}
	return nil
}
