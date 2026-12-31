// Package ffmpeg locates the ffmpeg executable that ships alongside sfjnip.
//
// Lookup order:
//  1. a user-configured path (settings)
//  2. ffmpeg.exe next to the program binary (sidecar distribution)
//  3. ffmpeg on the system PATH
//
// An empty result means recording degrades to the built-in GIF encoder.
package ffmpeg

import (
	"os"
	"os/exec"
	"path/filepath"
	"sync"
)

const exeName = "ffmpeg.exe"

var (
	mu     sync.Mutex
	cached string
)

// Resolve returns a usable ffmpeg path or "" when none was found.
func Resolve(configured string) string {
	mu.Lock()
	defer mu.Unlock()

	if configured != "" {
		if usable(configured) {
			cached = configured
			return configured
		}
		// A configured path that no longer exists falls through to defaults.
	}

	if cached != "" && usable(cached) {
		return cached
	}

	// Sidecar: next to the running executable, or in its `bin` subdirectory.
	if self, err := os.Executable(); err == nil {
		dir := filepath.Dir(self)
		for _, p := range []string{
			filepath.Join(dir, exeName),
			filepath.Join(dir, "bin", exeName),
		} {
			if usable(p) {
				cached = p
				return p
			}
		}
	}

	// System PATH as a last resort.
	if p, err := exec.LookPath("ffmpeg"); err == nil {
		cached = p
		return p
	}
	return ""
}

// Available reports whether ffmpeg can be found at all.
func Available(configured string) bool {
	return Resolve(configured) != ""
}

func usable(path string) bool {
	if filepath.Base(path) != exeName {
		// Allow full paths with a different case/suffix, but require a file.
	}
	info, err := os.Stat(path)
	return err == nil && !info.IsDir()
}
