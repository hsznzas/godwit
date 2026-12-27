package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestSkippedIn(t *testing.T) {
	file := filepath.Join(t.TempDir(), "updater.json")
	if got := skippedIn(file); got != "" {
		t.Errorf("no file: %q", got)
	}
	for body, want := range map[string]string{`{"skippedVersion":"1.51.0"}`: "1.51.0", `{}`: "", `{`: ""} {
		if err := os.WriteFile(file, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := skippedIn(file); got != want {
			t.Errorf("%s: %q, want %q", body, got, want)
		}
	}
}
