package hotkey

import (
	"testing"
	"time"

	"fluidsnip/internal/actions"
)

func t0() time.Time { return time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC) }

func TestParseSequence(t *testing.T) {
	seq, err := Parse("<ctrl, alt, win+x>")
	if err != nil {
		t.Fatal(err)
	}
	if len(seq) != 3 {
		t.Fatalf("want 3 steps, got %d", len(seq))
	}
	if seq[0].Key != "ctrl" || seq[0].Mods != 0 ||
		seq[1].Key != "alt" || seq[1].Mods != 0 ||
		seq[2].Key != "x" || seq[2].Mods != ModWin {
		t.Fatalf("unexpected steps: %+v", seq)
	}
	if got := seq.String(); got != "<ctrl,alt,win+x>" {
		t.Fatalf("round-trip = %q", got)
	}

	combo, err := Parse("Ctrl+Shift+S")
	if err != nil {
		t.Fatal(err)
	}
	if len(combo) != 1 || combo[0].Key != "s" || combo[0].Mods != ModCtrl|ModShift {
		t.Fatalf("unexpected combo: %+v", combo)
	}

	// 用户随手输入的空格与大小写都会被规范化为紧凑形式。
	spaced, err := Parse("<f4,  F4 >")
	if err != nil {
		t.Fatal(err)
	}
	if got := spaced.String(); got != "<f4,f4>" {
		t.Fatalf("canonical = %q, want %q", got, "<f4,f4>")
	}
	if plus, err := Parse("ctrl + a"); err != nil || plus.String() != "<ctrl+a>" {
		t.Fatalf("plus-spaced parse: %v %q", err, plus.String())
	}
}

func TestParseErrors(t *testing.T) {
	for _, raw := range []string{"<ctrl, alt", "<ctrl+alt+>", "<ctrl, nope+x>", "<ctrl+alt+shift>"} {
		if _, err := Parse(raw); err == nil {
			t.Errorf("%q should fail", raw)
		}
	}
}

func TestMatcherThreeStepSequence(t *testing.T) {
	m, err := NewMatcher(map[actions.ID]string{actions.CaptureRegion: "<ctrl, alt, win+x>"})
	if err != nil {
		t.Fatal(err)
	}
	now := t0()
	steps := []Event{
		{Key: "ctrl", Mods: ModCtrl, Down: true},
		{Key: "ctrl", Mods: ModCtrl, Down: false},
		{Key: "alt", Mods: ModAlt, Down: true},
		{Key: "alt", Mods: ModAlt, Down: false},
		{Key: "win", Mods: ModWin, Down: true},
		{Key: "x", Mods: ModWin, Down: true},
	}
	var got actions.ID
	for i, e := range steps {
		action, _ := m.Process(e, now)
		if i < len(steps)-1 && action != "" {
			t.Fatalf("step %d triggered %q too early", i, action)
		}
		if i == len(steps)-1 {
			got = action
		}
		now = now.Add(100 * time.Millisecond)
	}
	if got != actions.CaptureRegion {
		t.Fatalf("got %q, want %q", got, actions.CaptureRegion)
	}
}

func TestMatcherTimeout(t *testing.T) {
	m, err := NewMatcher(map[actions.ID]string{actions.CaptureFull: "<f1, f2>"})
	if err != nil {
		t.Fatal(err)
	}
	now := t0()
	m.Process(Event{Key: "f1", Down: true}, now)
	_, _ = m.Process(Event{Key: "f2", Down: true}, now.Add(SequenceTimeout+time.Second))
	action, _ := m.Process(Event{Key: "f1", Down: true}, now.Add(SequenceTimeout+2*time.Second))
	if action != "" {
		t.Fatalf("stale progress should not trigger %q", action)
	}
}

// TestMatcherSharedPrefix pins the fix for bindings that start with the same
// key: "<f4, f4>" and "<f4, f3>" must BOTH complete, no matter which order
// the matcher happens to store them in (map iteration is randomized).
func TestMatcherSharedPrefix(t *testing.T) {
	bindings := map[actions.ID]string{
		actions.CaptureRegion: "<f4, f4>",
		actions.ShowClipHist:  "<f4, f3>",
	}
	// Reload a few times so both storage orders get exercised.
	for round := 0; round < 8; round++ {
		m, err := NewMatcher(bindings)
		if err != nil {
			t.Fatal(err)
		}
		now := t0()

		id, _ := m.Process(Event{Key: "f4", Down: true}, now)
		if id != "" {
			t.Fatalf("round %d: first f4 triggered %q", round, id)
		}
		id, sup := m.Process(Event{Key: "f4", Down: true}, now.Add(100*time.Millisecond))
		if id != actions.CaptureRegion || !sup {
			t.Fatalf("round %d: f4,f4 → %q (sup=%v), want %q", round, id, sup, actions.CaptureRegion)
		}

		now = now.Add(time.Second)
		id, _ = m.Process(Event{Key: "f4", Down: true}, now)
		if id != "" {
			t.Fatalf("round %d: first f4 triggered %q", round, id)
		}
		id, sup = m.Process(Event{Key: "f3", Down: true}, now.Add(100*time.Millisecond))
		if id != actions.ShowClipHist || !sup {
			t.Fatalf("round %d: f4,f3 → %q (sup=%v), want %q", round, id, sup, actions.ShowClipHist)
		}
	}
}

// TestMatcherPrefixDoesNotSwallowSinglePress keeps the guarantee that a
// pending shared prefix passes through to the focused app untouched.
func TestMatcherPrefixDoesNotSwallowSinglePress(t *testing.T) {
	m, err := NewMatcher(map[actions.ID]string{
		actions.CaptureRegion: "<f4, f4>",
		actions.RecordFull:    "<f5>",
	})
	if err != nil {
		t.Fatal(err)
	}
	now := t0()
	// f4 starts a pending sequence; the key itself must not be suppressed.
	_, sup := m.Process(Event{Key: "f4", Down: true}, now)
	if sup {
		t.Fatal("pending prefix f4 must not be swallowed")
	}
	// A single-step binding still fires immediately.
	id, _ := m.Process(Event{Key: "f5", Down: true}, now.Add(100*time.Millisecond))
	if id != actions.RecordFull {
		t.Fatalf("f5 → %q, want %q", id, actions.RecordFull)
	}
}
