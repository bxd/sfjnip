//go:build windows

package fonts

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"golang.org/x/sys/windows/registry"
)

// list builds the font family list from the system font registry. Registry
// value names are the family names (e.g. "Microsoft YaHei & Microsoft YaHei UI
// (TrueType)" -> "msyh.ttc"), so one pass yields both the families and their
// files without parsing font data.
func list() []string {
	prepare()
	return families
}

func file(family string) (string, error) {
	prepare()
	if path, ok := fileMap[strings.ToLower(family)]; ok {
		return path, nil
	}
	return "", fmt.Errorf("系统中没有字体 %q", family)
}

var (
	listOnce sync.Once
	families []string
	fileMap  map[string]string
)

func prepare() {
	listOnce.Do(func() {
		fileMap = make(map[string]string)
		seen := make(map[string]bool)
		var collected []string
		for _, root := range []registry.Key{registry.LOCAL_MACHINE, registry.CURRENT_USER} {
			key, err := registry.OpenKey(root, `SOFTWARE\Microsoft\Windows NT\CurrentVersion\Fonts`, registry.QUERY_VALUE)
			if err != nil {
				continue
			}
			names, err := key.ReadValueNames(-1)
			if err == nil {
				for _, entry := range names {
					value, _, err := key.GetStringValue(entry)
					if err != nil || value == "" {
						continue
					}
					path := filepath.Join(windowsDir(), value)
					if _, err := os.Stat(path); err != nil {
						continue
					}
					for _, family := range familiesOf(entry) {
						key := strings.ToLower(family)
						if seen[key] {
							continue
						}
						seen[key] = true
						fileMap[key] = path
						collected = append(collected, family)
					}
				}
			}
			key.Close()
		}
		sort.Strings(collected)
		families = collected
	})
}

// familiesOf extracts family names from a registry entry such as
// "Microsoft YaHei & Microsoft YaHei UI (TrueType)". Style variants of a
// family ("Arial Bold") are skipped so the list shows base families only.
func familiesOf(entry string) []string {
	entry = strings.TrimSuffix(entry, ")")
	// Drop the file-format marker: "(TrueType", "(OpenType", ...
	if i := strings.LastIndex(entry, "("); i > 0 {
		entry = entry[:i]
	}
	parts := strings.Split(entry, "&")
	out := make([]string, 0, len(parts))
	for _, part := range parts {
		family := strings.TrimSpace(part)
		if family == "" || strings.HasPrefix(family, "@") {
			continue
		}
		if isStyleVariant(family) {
			continue
		}
		out = append(out, family)
	}
	return out
}

// styleWords are weight/slant suffixes that mark a variant of a base family.
var styleWords = []string{
	" Bold", " Italic", " Light", " Thin", " Black", " SemiBold",
	" ExtraBold", " ExtraLight", " Medium", " Regular", " Oblique",
}

func isStyleVariant(family string) bool {
	for _, w := range styleWords {
		if strings.HasSuffix(family, w) {
			return true
		}
	}
	return false
}

func windowsDir() string {
	dir := os.Getenv("WINDIR")
	if dir == "" {
		dir = `C:\Windows`
	}
	return filepath.Join(dir, "Fonts")
}
