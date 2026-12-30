package control

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/wyx2685/v2node/common/instance"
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

// A second v2node on the machine must restart itself, not its neighbour.
func TestSecondInstanceStaysOnItsOwnService(t *testing.T) {
	old := instance.Name
	instance.Name = "v2node1"
	t.Cleanup(func() { instance.Name = old })

	dir := t.TempDir()
	script := "#!/bin/sh\necho \"$@\" > " + filepath.Join(dir, "called") + "\n"
	if err := os.WriteFile(filepath.Join(dir, "systemctl"), []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	if err := Restart(); err != nil {
		t.Fatal(err)
	}
	called, _ := os.ReadFile(filepath.Join(dir, "called"))
	if got := strings.TrimSpace(string(called)); got != "--no-block restart v2node1" {
		t.Fatalf("systemctl %s", got)
	}

	for tag, want := range map[string]bool{"v0.4.18": false, "v0.3.99": false, "v0.4.19": true, "v0.4.100": true, "v1.0.0": true} {
		if knowsInstance(tag) != want {
			t.Errorf("%s: want %v", tag, want)
		}
	}
	if _, err := selfUpdate("v0.4.18", ""); err == nil || !strings.Contains(err.Error(), "v0.4.19") {
		t.Fatalf("downgrade to a release without this support: %v", err)
	}
	instance.Name = "v2node-hido"
	if knowsInstance("v0.4.19") || !knowsInstance("v0.4.20") {
		t.Error("a chosen name needs v0.4.20")
	}
}
