// Package hotkey parses and matches multi-step key sequences such as
// "<ctrl, alt, win+x>" and listens for them globally on Windows.
//
// A binding is a comma-separated list of steps inside optional angle brackets.
// Each step is a '+' separated combination of modifiers and a final key:
// "<ctrl+shift+s>" is one step, "<ctrl, alt, win+x>" is three steps pressed in
// order: Ctrl, then Alt, then Win+X. A step that contains only a modifier name
// means pressing that modifier alone.
package hotkey

import (
	"fmt"
	"strconv"
	"strings"
)

// Modifiers is a bit set of held modifier keys.
type Modifiers uint8

const (
	ModCtrl Modifiers = 1 << iota
	ModAlt
	ModShift
	ModWin
)

// Step is one input in a sequence. Key is a normalized key name; for a
// modifier-only step, Key is that modifier's name and Mods is zero.
type Step struct {
	Mods Modifiers
	Key  string
}

// Sequence is an ordered list of steps.
type Sequence []Step

var modifierNames = map[string]Modifiers{
	"ctrl":  ModCtrl,
	"alt":   ModAlt,
	"shift": ModShift,
	"win":   ModWin,
}

var aliases = map[string]string{
	"control":    "ctrl",
	"option":     "alt",
	"meta":       "win",
	"super":      "win",
	"cmd":        "win",
	"command":    "win",
	"esc":        "escape",
	"return":     "enter",
	"spacebar":   "space",
	"del":        "delete",
	"ins":        "insert",
	"pgup":       "pageup",
	"pgdn":       "pagedown",
	"comma":      ",",
	"period":     ".",
	"dot":        ".",
	"slash":      "/",
	"semicolon":  ";",
	"quote":      "'",
	"apostrophe": "'",
	"lbracket":   "[",
	"rbracket":   "]",
	"backslash":  "\\",
	"minus":      "-",
	"equal":      "=",
	"grave":      "`",
	"tilde":      "`",
}

// IsModifier reports whether name is a normalized modifier name.
func IsModifier(name string) bool {
	_, ok := modifierNames[name]
	return ok
}

func normalizeToken(raw string) string {
	token := strings.ToLower(strings.TrimSpace(raw))
	if alias, ok := aliases[token]; ok {
		return alias
	}
	return token
}

func modBit(name string) Modifiers {
	return modifierNames[name]
}

func validKey(name string) bool {
	if IsModifier(name) {
		return true
	}
	if len(name) == 1 {
		c := name[0]
		return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || strings.ContainsRune(",./;'[]\\-=", rune(c))
	}
	switch name {
	case "escape", "enter", "space", "tab", "backspace", "delete", "insert",
		"home", "end", "pageup", "pagedown", "left", "right", "up", "down",
		"capslock", "numlock", "scrolllock", "printscreen":
		return true
	}
	if strings.HasPrefix(name, "f") && len(name) >= 2 && len(name) <= 3 {
		if n, err := strconv.Atoi(name[1:]); err == nil && n >= 1 && n <= 24 {
			return true
		}
	}
	if strings.HasPrefix(name, "numpad") {
		return true
	}
	return false
}

// Parse converts a binding string into a Sequence. An empty or whitespace-only
// string yields an empty sequence, meaning the action has no hotkey.
func Parse(raw string) (Sequence, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return nil, nil
	}
	if strings.HasPrefix(text, "<") {
		if !strings.HasSuffix(text, ">") {
			return nil, fmt.Errorf("热键 %q 缺少结尾的 '>'", raw)
		}
		text = strings.TrimSpace(text[1 : len(text)-1])
	} else if strings.Contains(text, ">") {
		return nil, fmt.Errorf("热键 %q 格式错误", raw)
	}
	if text == "" {
		return nil, fmt.Errorf("热键 %q 为空", raw)
	}

	parts := strings.Split(text, ",")
	seq := make(Sequence, 0, len(parts))
	for _, part := range parts {
		tokens := strings.Split(part, "+")
		if len(tokens) == 0 {
			return nil, fmt.Errorf("热键 %q 含空步骤", raw)
		}
		normalized := make([]string, 0, len(tokens))
		for _, t := range tokens {
			n := normalizeToken(t)
			if n == "" {
				return nil, fmt.Errorf("热键 %q 含空按键", raw)
			}
			normalized = append(normalized, n)
		}
		if len(normalized) == 1 {
			name := normalized[0]
			if !validKey(name) {
				return nil, fmt.Errorf("热键 %q 中的 %q 不是有效按键", raw, name)
			}
			seq = append(seq, Step{Key: name})
			continue
		}
		var mods Modifiers
		for _, name := range normalized[:len(normalized)-1] {
			bit := modBit(name)
			if bit == 0 {
				return nil, fmt.Errorf("热键 %q 中的 %q 不是修饰键", raw, name)
			}
			mods |= bit
		}
		key := normalized[len(normalized)-1]
		if IsModifier(key) || !validKey(key) {
			return nil, fmt.Errorf("热键 %q 中的 %q 不是有效主键", raw, key)
		}
		seq = append(seq, Step{Mods: mods, Key: key})
	}
	return seq, nil
}

// String formats the sequence in the canonical compact form "<ctrl,alt+win+x>":
// steps joined by commas without spaces, regardless of how the user typed it.
func (s Sequence) String() string {
	if len(s) == 0 {
		return ""
	}
	parts := make([]string, 0, len(s))
	for _, step := range s {
		var tokens []string
		for _, name := range []string{"ctrl", "alt", "shift", "win"} {
			if step.Mods&modBit(name) != 0 {
				tokens = append(tokens, name)
			}
		}
		tokens = append(tokens, step.Key)
		parts = append(parts, strings.Join(tokens, "+"))
	}
	return "<" + strings.Join(parts, ",") + ">"
}

// AllowedModifiers returns the union of all modifier bits that may legitimately
// be held when reaching step index.
func (s Sequence) AllowedModifiers(index int) Modifiers {
	var allowed Modifiers
	for i := 0; i <= index && i < len(s); i++ {
		allowed |= s[i].Mods
		if bit := modBit(s[i].Key); bit != 0 {
			allowed |= bit
		}
	}
	return allowed
}
