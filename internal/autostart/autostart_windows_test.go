package autostart

import (
	"os"
	"testing"
)

func TestCommandQuotesExecutable(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	got, err := command()
	if err != nil {
		t.Fatal(err)
	}
	if want := `"` + exe + `"`; got != want {
		t.Fatalf("command() = %q, want %q", got, want)
	}
}
