// Package config loads and saves user settings as JSON under the user's config directory.
package config

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"

	"fluidsnip/internal/actions"
)

// AutoSaveConfig controls where finished captures land automatically.
type AutoSaveConfig struct {
	Enabled bool   `json:"enabled"`
	Dir     string `json:"dir"` // empty = default (Pictures/sfjnip)
}

// RecordConfig controls screen recording behaviour.
type RecordConfig struct {
	FPS        int    `json:"fps"`         // capture frame rate, 5..30
	Format     string `json:"format"`      // preferred output: "mp4" or "gif"
	MaxSeconds int    `json:"max_seconds"` // hard cap per recording
	AutoPost   bool   `json:"auto_post"`   // open the trim/optimize window after recording
	FFmpegPath string `json:"ffmpeg_path"` // override; empty = sidecar next to exe
	Audio      bool   `json:"audio"`       // include system audio in MP4 recordings
}

// ClipboardConfig controls clipboard history tracking.
type ClipboardConfig struct {
	Enabled bool `json:"enabled"`
	Max     int  `json:"max"` // number of entries kept
}

// Config holds persistent settings.
type Config struct {
	Hotkeys      map[actions.ID]string      `json:"hotkeys"`
	LocalHotkeys map[actions.LocalID]string `json:"local_hotkeys"`
	AutoSave     AutoSaveConfig             `json:"auto_save"`
	Record       RecordConfig               `json:"record"`
	Clipboard    ClipboardConfig            `json:"clipboard"`
}

// DefaultAutoSaveDir is where captures go when no directory is configured.
func DefaultAutoSaveDir() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, "Pictures", "sfjnip")
}

// Default returns the built-in settings. An empty hotkey string disables a binding.
func Default() Config {
	return Config{
		Hotkeys: map[actions.ID]string{
			actions.CaptureRegion: "<f1>",
			actions.CaptureFull:   "<f3>",
			actions.PinLast:       "<f2>",
			actions.ShowSettings:  "",
			actions.RecordRegion:  "",
			actions.RecordFull:    "",
			actions.ShowClipHist:  "",
			actions.VideoEdit:     "",
		},
		LocalHotkeys: map[actions.LocalID]string{
			actions.LocalToolRect:     "r",
			actions.LocalToolEllipse:  "e",
			actions.LocalToolArrow:    "a",
			actions.LocalToolText:     "t",
			actions.LocalToolMosaic:   "m",
			actions.LocalUndo:         "ctrl+z",
			actions.LocalRedo:         "ctrl+y",
			actions.LocalConfirm:      "enter",
			actions.LocalCancel:       "escape",
			actions.LocalRecordToggle: "win+alt+x",
			actions.LocalRecordCancel: "win+esc",
			actions.LocalCopy:         "ctrl+c",
			actions.LocalSave:         "ctrl+s",
			actions.LocalPin:          "ctrl+shift+p",
		},
		AutoSave: AutoSaveConfig{
			Enabled: true,
			Dir:     "", // resolved to DefaultAutoSaveDir at use time
		},
		Record: RecordConfig{
			FPS:        15,
			Format:     "mp4",
			MaxSeconds: 60,
			AutoPost:   true,
			Audio:      true,
		},
		Clipboard: ClipboardConfig{
			Enabled: true,
			Max:     50,
		},
	}
}

// normalize repairs missing or out-of-range values after loading.
func (c *Config) Normalize() {
	def := Default()
	if c.Hotkeys == nil {
		c.Hotkeys = def.Hotkeys
	}
	for id, v := range def.Hotkeys {
		if _, ok := c.Hotkeys[id]; !ok {
			c.Hotkeys[id] = v
		}
	}
	if c.LocalHotkeys == nil {
		c.LocalHotkeys = def.LocalHotkeys
	}
	for id, v := range def.LocalHotkeys {
		if _, ok := c.LocalHotkeys[id]; !ok {
			c.LocalHotkeys[id] = v
		}
	}
	if c.Record.FPS < 5 || c.Record.FPS > 30 {
		c.Record.FPS = def.Record.FPS
	}
	if c.Record.Format != "gif" {
		c.Record.Format = "mp4"
	}
	if c.Record.MaxSeconds < 5 {
		c.Record.MaxSeconds = def.Record.MaxSeconds
	}
	if c.Record.MaxSeconds > 300 {
		c.Record.MaxSeconds = 300
	}
	if c.Clipboard.Max < 5 {
		c.Clipboard.Max = def.Clipboard.Max
	}
	if c.Clipboard.Max > 500 {
		c.Clipboard.Max = 500
	}
}

// Path returns the absolute path of the settings file. The directory was
// renamed from FluidSnip to sfjnip; an existing old directory is migrated
// by a plain rename on first run.
func Path() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	root := filepath.Join(dir, "sfjnip")
	if _, err := os.Stat(root); errors.Is(err, os.ErrNotExist) {
		old := filepath.Join(dir, "FluidSnip")
		if _, oerr := os.Stat(old); oerr == nil {
			if rerr := os.Rename(old, root); rerr != nil {
				return "", rerr
			}
		}
	}
	return filepath.Join(root, "config.json"), nil
}

// Load reads the settings file, returning defaults when it does not exist.
func Load() (Config, error) {
	path, err := Path()
	if err != nil {
		return Config{}, err
	}
	data, err := os.ReadFile(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Default(), nil
		}
		return Config{}, err
	}
	cfg := Default()
	if err := json.Unmarshal(data, &cfg); err != nil {
		return Config{}, err
	}
	cfg.Normalize()
	// The recording toggle used to default to plain Enter, which is too
	// common while recording another application. Upgrade configs that still
	// hold that old default; a deliberate custom binding is left alone.
	if cfg.LocalHotkeys[actions.LocalRecordToggle] == "enter" {
		cfg.LocalHotkeys[actions.LocalRecordToggle] = Default().LocalHotkeys[actions.LocalRecordToggle]
	}
	return cfg, nil
}

// Save writes the settings file, creating its directory when needed.
func (c Config) Save() error {
	path, err := Path()
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}
