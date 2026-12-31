package hotkey

import "testing"

func TestMatchesCombo(t *testing.T) {
	cases := []struct {
		binding, key string
		mods         Modifiers
		want         bool
	}{
		{"r", "r", 0, true},
		{"r", "r", ModShift, false},
		{"ctrl+z", "z", ModCtrl, true},
		{"ctrl+z", "z", 0, false},
		{"ctrl+shift+p", "p", ModCtrl | ModShift, true},
		{"ctrl+shift+p", "p", ModCtrl, false},
		{"enter", "enter", 0, true},
		{"escape", "escape", 0, true},
		{"<ctrl, alt, win+x>", "x", ModCtrl, false}, // 序列不是组合
		{"", "r", 0, false},
		{"bogus!", "r", 0, false},
	}
	for _, tc := range cases {
		if got := MatchesCombo(tc.binding, tc.key, tc.mods); got != tc.want {
			t.Errorf("MatchesCombo(%q, %q, %d) = %v, want %v", tc.binding, tc.key, tc.mods, got, tc.want)
		}
	}
}
