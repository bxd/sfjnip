package ui

import (
	"testing"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
)

// TestDraftCommitAppendsAtCaret pins the commit contract for the append-only
// draft: committed IME text goes to the END of the current text, never
// rebuilt from the commit's stale Before/After baseline — otherwise a
// newline inserted between sessions is dropped or the character lands
// before it (end of the previous line).
func TestDraftCommitAppendsAtCaret(t *testing.T) {
	c := &captureCanvas{edit: &textDraft{text: "abc\n"}}
	d := &draftComposition{c: c, gen: 0}

	// Stale baseline "abc" predates the Enter keystroke: the committed
	// character must land after the newline, not at the old line's end.
	if ok := d.Commit(fluidui.TextInputCommit{Before: "abc", Text: "好", After: ""}); !ok {
		t.Fatal("commit rejected")
	}
	if got := c.edit.text; got != "abc\n好" {
		t.Fatalf("text = %q, want %q", got, "abc\n好")
	}

	// A fresh baseline containing the newline still appends cleanly.
	if ok := d.Commit(fluidui.TextInputCommit{Before: "abc\n好", Text: "！"}); !ok {
		t.Fatal("second commit rejected")
	}
	if got := c.edit.text; got != "abc\n好！" {
		t.Fatalf("text = %q, want %q", got, "abc\n好！")
	}

	// Unrelated baselines also append, never clobbering existing text.
	if ok := d.Commit(fluidui.TextInputCommit{Before: "zzz", Text: "x"}); !ok {
		t.Fatal("fallback commit rejected")
	}
	if got := c.edit.text; got != "abc\n好！x" {
		t.Fatalf("text = %q, want %q", got, "abc\n好！x")
	}
}
