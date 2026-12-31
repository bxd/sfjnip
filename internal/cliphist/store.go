// Package cliphist keeps a bounded history of clipboard contents so the user
// can re-copy past items.
//
// The store is UI- and platform-agnostic; the Windows listener that feeds it
// lives in listener_windows.go.
package cliphist

import (
	"bytes"
	"image"
	"image/png"
	"sync"
	"time"

	"golang.org/x/image/draw"
)

// Kind distinguishes the two content types we track.
type Kind int

const (
	Text Kind = iota
	Image
)

// Entry is one clipboard snapshot.
//
// Image payloads are kept PNG-compressed with a small decoded thumbnail.
// A full-resolution RGBA frame of a 2560x1440 screen is ~14 MB raw, which
// made a 50-entry history cost up to 700 MB; PNG is ~2-5 MB per screenshot
// and the full frame is decoded only at copy time (~50 ms, once).
type Entry struct {
	Seq   uint64
	Time  time.Time
	Kind  Kind
	Text  string // for Kind == Text
	PNG   []byte // for Kind == Image: full-fidelity PNG bytes
	W, H  int    // for Kind == Image: pixel dimensions
	Thumb *image.RGBA
}

// DecodeImage decodes the full-resolution image of an image entry. Returns
// nil for text entries. The decode happens once per copy; callers must not
// hold the result longer than needed.
func (e Entry) DecodeImage() image.Image {
	if e.Kind != Image || len(e.PNG) == 0 {
		return nil
	}
	img, err := png.Decode(bytes.NewReader(e.PNG))
	if err != nil {
		return nil
	}
	return img
}

// Store is a bounded, thread-safe history.
type Store struct {
	mu       sync.Mutex
	entries  []Entry // newest first
	max      int
	nextSeq  uint64
	callback func(Entry)
}

// NewStore returns a store keeping up to max entries.
func NewStore(max int) *Store {
	return &Store{max: max, nextSeq: 1}
}

// OnAdd registers a callback fired (on the listener goroutine) for each new
// entry; used by the UI to refresh its list.
func (s *Store) OnAdd(fn func(Entry)) {
	s.mu.Lock()
	s.callback = fn
	s.mu.Unlock()
}

// Add appends an entry, trimming the oldest ones beyond capacity. Duplicate
// consecutive content is refreshed (bumped to the top) instead of added.
func (s *Store) Add(e Entry) {
	s.mu.Lock()
	if s.max <= 0 {
		s.mu.Unlock()
		return
	}
	// Deduplicate: same content as the newest entry just refreshes it.
	if len(s.entries) > 0 {
		top := s.entries[0]
		if sameContent(top, e) {
			s.entries[0].Time = e.Time
			s.mu.Unlock()
			return
		}
	}
	e.Seq = s.nextSeq
	s.nextSeq++
	if len(s.entries) == 0 {
		s.entries = append(s.entries, e)
	} else {
		// Insert at front.
		s.entries = append([]Entry{e}, s.entries...)
	}
	if len(s.entries) > s.max {
		s.entries = s.entries[:s.max]
	}
	fn := s.callback
	s.mu.Unlock()

	if fn != nil {
		fn(e)
	}
}

// List returns a copy of the history, newest first.
func (s *Store) List() []Entry {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]Entry, len(s.entries))
	copy(out, s.entries)
	return out
}

// Remove deletes one entry by sequence number.
func (s *Store) Remove(seq uint64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, e := range s.entries {
		if e.Seq == seq {
			s.entries = append(s.entries[:i], s.entries[i+1:]...)
			return
		}
	}
}

// Clear drops the whole history.
func (s *Store) Clear() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.entries = nil
}

// SetMax adjusts capacity, trimming when it shrinks.
func (s *Store) SetMax(max int) {
	if max < 1 {
		max = 1
	}
	s.mu.Lock()
	s.max = max
	if len(s.entries) > max {
		s.entries = s.entries[:max]
	}
	s.mu.Unlock()
}

// MakeImageEntry builds a history entry from a full-resolution frame,
// PNG-encoding it and extracting a small thumbnail. The RGBA source is NOT
// retained; it becomes collectable as soon as this returns, so the caller
// should drop its reference right away.
func MakeImageEntry(now time.Time, img *image.RGBA) (Entry, bool) {
	if img == nil {
		return Entry{}, false
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return Entry{}, false
	}
	b := img.Bounds()
	return Entry{
		Time:  now,
		Kind:  Image,
		PNG:   buf.Bytes(),
		W:     b.Dx(),
		H:     b.Dy(),
		Thumb: thumbnail(img, 96, 56),
	}, true
}

// thumbnail scales an image to fit within w×h preserving aspect.
func thumbnail(img image.Image, w, h int) *image.RGBA {
	b := img.Bounds()
	scale := min(float64(w)/float64(b.Dx()), float64(h)/float64(b.Dy()), 1)
	if scale >= 1 {
		out := image.NewRGBA(b)
		draw.Draw(out, b, img, b.Min, draw.Src)
		return out
	}
	dw, dh := int(float64(b.Dx())*scale), int(float64(b.Dy())*scale)
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	draw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, b, draw.Src, nil)
	return dst
}

func sameContent(a, b Entry) bool {
	if a.Kind != b.Kind {
		return false
	}
	if a.Kind == Text {
		return a.Text == b.Text
	}
	// PNG bytes are deterministic for identical pixel data from our own
	// encoder, so byte equality is an exact (and cheap) identity check.
	return bytes.Equal(a.PNG, b.PNG) && a.W == b.W && a.H == b.H
}
