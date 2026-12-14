package conf

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestQuietDefaultAndExplicitLogs(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	if err := EditJSON(path, true, func(doc map[string]any) error { doc["Nodes"] = []any{}; return nil }); err != nil {
		t.Fatal(err)
	}
	c := New()
	if err := c.LoadFromPath(path); err != nil || c.LogConfig.Level != "none" || c.LogConfig.Access != "none" || c.NodeConfigs == nil {
		t.Fatalf("generated defaults: %+v %v", c, err)
	}
	for doc, want := range map[string]string{
		`{"Nodes":[]}`: "none",
		`{"Nodes":[],"Log":{"Output":"custom.log"}}`:                                      "info",
		`{"Nodes":[],"Log":{"Access":"access.log"}}`:                                      "info",
		`{"Nodes":[],"Log":{"Level":"none","Output":"custom.log"}}`:                       "none",
		`{"Nodes":[],"Log":{"Level":"warning"}}`:                                          "warning",
		`{"Nodes":[],"Log":{"Level":"warning","Output":"","Access":"none"}}`:              "none",
		`{"Nodes":[],"Log":{"Level":"warning","Output":""}}`:                              "warning",
		`{"Nodes":[],"Log":{"Level":"warning","Access":"none"}}`:                          "warning",
		`{"Nodes":[],"Log":{"Level":"warning","Output":"app.log","Access":"none"}}`:       "warning",
		`{"Nodes":[],"Log":{"Level":"warning","Output":"","Access":"access.log"}}`:        "warning",
		`{"Nodes":[],"Log":{"Level":"warning","Output":"","Access":"none","Extra":true}}`: "warning",
		`{"Nodes":[],"Log":{"Level":"info","Output":"","Access":"none"}}`:                 "info",
	} {
		if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
		c := New()
		if err := c.LoadFromPath(path); err != nil || c.LogConfig.Level != want || c.NodeConfigs == nil || len(c.NodeConfigs) != 0 {
			t.Fatalf("%s: %+v %v", doc, c, err)
		}
		if data, err := os.ReadFile(path); err != nil || string(data) != doc {
			t.Fatalf("loading changed the config file: %s, %v", data, err)
		}
	}
}

func TestExactNodeID(t *testing.T) {
	for _, v := range []any{json.Number("61"), json.Number("61.00"), "61", "61.0"} {
		if !SameNodeID(v, 61) {
			t.Errorf("missed %v", v)
		}
	}
	for _, v := range []any{json.Number("61.00000000000000001"), "61.", "61.1", nil} {
		if SameNodeID(v, 61) {
			t.Errorf("accepted %v", v)
		}
	}
}
