package control

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestReconfigPreservesNodeSettings(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	const original = `{"Nodes":[{"NodeID":7.5,"ApiKey":"other"},{"NodeID":"7","ApiKey":"old","MosvpnKey":"keep","Extra":9007199254740993}]}`
	if err := os.WriteFile(path, []byte(original), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := rewriteNodeConfig(path, 7, "", "new"); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"ApiKey": "new"`, `"ApiKey": "other"`, `"MosvpnKey": "keep"`, "9007199254740993"} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("lost setting %s", want)
		}
	}
	if info, err := os.Stat(path); err != nil || (runtime.GOOS != "windows" && info.Mode().Perm() != 0600) {
		t.Fatalf("wrong mode: %v, %v", info, err)
	}
	if _, err := rewriteNodeConfig(path, 8, "missing", ""); err == nil {
		t.Fatal("missing node accepted")
	}
	if after, err := os.ReadFile(path); err != nil || string(after) != string(raw) {
		t.Fatal("failed edit changed config")
	}
}

func TestUpdateRejectsEmptyBinary(t *testing.T) {
	h := newUpdateHost(t, releaseZip(t, ""), 200)
	if _, err := selfUpdate("v9.9.9", h.config); err == nil || h.binary(t) != "OLDBIN" {
		t.Fatal("empty binary accepted or original changed")
	}
	h.assertNoWorkFiles(t)
}
