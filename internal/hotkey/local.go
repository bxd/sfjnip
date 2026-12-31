package hotkey

// MatchesCombo reports whether a pressed key combination matches a single-step
// binding such as "r" or "ctrl+shift+p". Bindings for local shortcuts are one
// combination, never a sequence: the held modifiers must equal the binding's
// exactly, so "ctrl+shift+z" does not fire "ctrl+z".
func MatchesCombo(binding, key string, mods Modifiers) bool {
	seq, err := Parse(binding)
	if err != nil || len(seq) != 1 {
		return false
	}
	return seq[0].Key == key && mods == seq[0].Mods
}
