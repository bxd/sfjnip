package hotkey

import (
	"testing"
	"time"

	"fluidsnip/internal/actions"
)

func TestF4F4Sequence(t *testing.T) {
	m, err := NewMatcher(map[actions.ID]string{actions.ShowSettings: "<f4, f4>"})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	id, sup := m.Process(Event{Key: "f4", Down: true}, now)
	if id != "" || sup {
		t.Fatalf("第一步不应触发: id=%q sup=%v", id, sup)
	}
	id, sup = m.Process(Event{Key: "f4", Down: true}, now.Add(300*time.Millisecond))
	if id != actions.ShowSettings {
		t.Fatalf("第二步应触发, got id=%q sup=%v", id, sup)
	}
}
