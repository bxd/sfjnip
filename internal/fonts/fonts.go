// Package fonts enumerates the fonts installed on the system and resolves a
// family name to a font file so text can be rasterised with the user's choice.
package fonts

// List returns the family names of the installed fonts, sorted and deduplicated.
func List() []string { return list() }

// File returns the path of the font file that provides family, if known.
func File(family string) (string, error) { return file(family) }
