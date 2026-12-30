package instance

import (
	"errors"
	"testing"
)

func TestNameFollowsInstallDirectory(t *testing.T) {
	for path, want := range map[string]string{
		"/usr/local/v2node/v2node":      "v2node",
		"/usr/local/v2node1/v2node":     "v2node1",
		"/usr/local/v2node12/v2node":    "v2node12",
		"/usr/local/bin/v2node":         "v2node", // Docker image
		"/usr/local/v2node-hido/v2node": "v2node-hido",
		"/usr/local/v2node-a-2/v2node":  "v2node-a-2",
		"/usr/local/v2node-/v2node":     "v2node",
		"/usr/local/v2node-A/v2node":    "v2node",
		"/opt/v2node-hido/v2node":       "v2node",
		"/usr/local/xv2node1/v2node":    "v2node",
		"/home/me/v2node-fork/v2node":   "v2node",
	} {
		if got := fromExecutable(path, nil); got != want {
			t.Errorf("%s: got %s, want %s", path, got, want)
		}
	}
	if got := fromExecutable("", errors.New("unknown")); got != Default {
		t.Errorf("unknown path: got %s", got)
	}
}
