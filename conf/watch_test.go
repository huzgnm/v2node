package conf

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestWatchSurvivesAtomicReplacement(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := os.WriteFile(path, []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	changed := make(chan struct{}, 8)
	w, err := watchConfig(path, 40*time.Millisecond, func() { changed <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	for i := range 2 {
		if err := EditJSON(path, false, func(doc map[string]any) error {
			doc["PprofPort"] = i
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		select {
		case <-changed:
		case <-time.After(3 * time.Second):
			t.Fatalf("replacement %d was missed", i+1)
		}
	}
	if err := os.WriteFile(path+".other", []byte("{}"), 0600); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
		t.Fatal("extra reload")
	case <-time.After(150 * time.Millisecond):
	}
}
