package hotkey

import (
	"fmt"
	"sync"
	"time"

	"fluidsnip/internal/actions"
)

// SequenceTimeout is the maximum idle time between two consecutive steps.
const SequenceTimeout = 2 * time.Second

// Event is a normalized keyboard input produced by the platform hook.
type Event struct {
	Key  string    // normalized key name, or modifier name for a modifier key
	Mods Modifiers // modifiers currently held
	Down bool      // true on key press; releases only update held state
}

// Matcher tracks progress through all configured sequences.
type Matcher struct {
	mu      sync.Mutex
	entries []*matchEntry
}

type matchEntry struct {
	action   actions.ID
	seq      Sequence
	progress int
	last     time.Time
}

// NewMatcher validates bindings and returns a ready matcher.
func NewMatcher(bindings map[actions.ID]string) (*Matcher, error) {
	m := &Matcher{}
	if err := m.Reload(bindings); err != nil {
		return nil, err
	}
	return m, nil
}

// Reload replaces all bindings atomically. Invalid bindings fail without
// changing the current set.
func (m *Matcher) Reload(bindings map[actions.ID]string) error {
	entries := make([]*matchEntry, 0, len(bindings))
	for id, raw := range bindings {
		seq, err := Parse(raw)
		if err != nil {
			return fmt.Errorf("%s: %w", id.Label(), err)
		}
		if len(seq) > 0 {
			entries = append(entries, &matchEntry{action: id, seq: seq})
		}
	}
	m.mu.Lock()
	m.entries = entries
	m.mu.Unlock()
	return nil
}

// Process feeds one keyboard event to the matcher. It returns the triggered
// action (or empty) and whether the platform hook should suppress the event so
// that Windows or the focused app does not also act on it.
func (m *Matcher) Process(e Event, now time.Time) (actions.ID, bool) {
	if !e.Down {
		return "", false
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	// Sequences may share a prefix (e.g. "<f4, f4>" and "<f4, f3>"): every
	// in-progress entry tracks the event independently, so no binding is
	// starved by another one that happens to be checked first.
	var action actions.ID
	var suppress bool
	for _, entry := range m.entries {
		if entry.progress == 0 {
			continue
		}
		if now.Sub(entry.last) > SequenceTimeout {
			entry.progress = 0
			continue
		}
		step := entry.seq[entry.progress]
		// A modifier that belongs to the expected combination is a prefix of
		// that step, not an unexpected key: keep waiting for the final key.
		if IsModifier(e.Key) && step.Mods&modBit(e.Key) != 0 {
			continue
		}
		if !stepMatches(e, step, entry.seq.AllowedModifiers(entry.progress)) {
			entry.progress = 0
			continue
		}
		wasMidSequence := entry.progress > 0
		entry.progress++
		entry.last = now
		if entry.progress == len(entry.seq) {
			entry.progress = 0
			if action == "" {
				action = entry.action
				suppress = shouldSuppress(e, step, wasMidSequence)
			}
		}
	}
	if action != "" {
		return action, suppress
	}

	// Start every sequence whose first step matches, not just the first one
	// found: entries sharing a prefix must all advance together.
	for _, entry := range m.entries {
		if entry.progress != 0 {
			continue
		}
		step := entry.seq[0]
		if !stepMatches(e, step, entry.seq.AllowedModifiers(0)) {
			continue
		}
		if len(entry.seq) == 1 {
			if action == "" {
				action = entry.action
				suppress = shouldSuppress(e, step, false)
			}
			continue
		}
		entry.progress = 1
		entry.last = now
	}
	return action, suppress
}

func stepMatches(e Event, step Step, allowed Modifiers) bool {
	if e.Key != step.Key {
		return false
	}
	if e.Mods&step.Mods != step.Mods {
		return false
	}
	// Reject any modifier that is neither required by this step nor allowed by
	// the prefix accumulated so far.
	return e.Mods&^allowed == 0
}

func shouldSuppress(e Event, step Step, midSequence bool) bool {
	if IsModifier(e.Key) {
		// Never swallow Ctrl/Alt/Shift/Win alone: that would break ordinary
		// shortcuts and menu activation.
		return false
	}
	return midSequence || step.Mods&ModWin != 0
}
