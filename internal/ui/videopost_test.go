package ui

import (
	"testing"

	"fluidsnip/internal/record"

	"github.com/wailsapp/wails/v3/pkg/fluidui"
)

func newEditorForTest(dur float64, deletes ...seg) *videoPostUI {
	s := &videoPostUI{
		res:       &record.Result{Duration: dur},
		startProp: fluidui.NewProperty("0.000"),
		endProp:   fluidui.NewProperty(fmt3(dur)),
	}
	s.deletes = deletes
	return s
}

func TestKeepIntervals(t *testing.T) {
	s := newEditorForTest(10)
	got := s.keepIntervals(0, 10)
	if len(got) != 1 || got[0].a != 0 || got[0].b != 10 {
		t.Fatalf("no deletes: got %v", got)
	}
}

func TestKeepIntervalsMiddleDelete(t *testing.T) {
	s := newEditorForTest(10, seg{3, 5})
	got := s.keepIntervals(0, 10)
	if len(got) != 2 || got[0].b != 3 || got[1].a != 5 {
		t.Fatalf("middle delete: got %v", got)
	}
}

func TestKeepIntervalsMultipleDeletes(t *testing.T) {
	s := newEditorForTest(10, seg{5, 6}, seg{1, 2})
	got := s.keepIntervals(0, 10)
	want := []seg{{0, 1}, {2, 5}, {6, 10}}
	if len(got) != len(want) {
		t.Fatalf("multi delete: got %v want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("multi delete: got %v want %v", got, want)
		}
	}
}

func TestKeepIntervalsClippedToTrim(t *testing.T) {
	s := newEditorForTest(10, seg{0, 4}, seg{9, 20})
	got := s.keepIntervals(2, 8)
	if len(got) != 1 || got[0].a != 4 || got[0].b != 8 {
		t.Fatalf("clipped: got %v", got)
	}
}

func TestKeepIntervalsTinyRemnantsDropped(t *testing.T) {
	// A delete right at the start leaves a too-short leading keep, which
	// should be dropped rather than producing a 20ms stutter.
	s := newEditorForTest(10, seg{0.02, 2})
	got := s.keepIntervals(0, 10)
	if len(got) != 1 || got[0].a != 2 {
		t.Fatalf("tiny remnants: got %v", got)
	}
}

func TestFmtT(t *testing.T) {
	cases := map[float64]string{
		0:     "00:00:00.000",
		1.5:   "00:00:01.500",
		62.25: "00:01:02.250",
		-3:    "00:00:00.000",
	}
	for in, want := range cases {
		if got := fmtT(in); got != want {
			t.Fatalf("fmtT(%v) = %q want %q", in, got, want)
		}
	}
}

func TestPreviewDims(t *testing.T) {
	w, h := previewDims(5120, 1440)
	if w != 640 || h != 180 {
		t.Fatalf("previewDims(5120,1440) = %d,%d", w, h)
	}
	w, h = previewDims(501, 100)
	if w != 500 || h != 100 {
		t.Fatalf("previewDims(501,100) = %d,%d", w, h)
	}
}
