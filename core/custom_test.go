package core

import (
	"testing"

	panel "github.com/wyx2685/v2node/api/v2board"
	"github.com/wyx2685/v2node/conf"
	"github.com/xtls/xray-core/app/router"
	"github.com/xtls/xray-core/core"
)

func routeWith(action, value string, match ...string) panel.Route {
	return panel.Route{Action: action, ActionValue: &value, Match: match}
}

func outboundTags(list []*core.OutboundHandlerConfig) map[string]bool {
	tags := map[string]bool{}
	for _, o := range list {
		tags[o.Tag] = true
	}
	return tags
}

func ruleTags(cfg *router.Config) map[string]int {
	tags := map[string]int{}
	for _, r := range cfg.GetRule() {
		tags[r.GetTag()]++
	}
	return tags
}

// The panel sent this legacy format on 21/12/2026. The current Xray fork
// rejects it, and its rule used to drop all matching traffic.
const legacySS = `{"tag":"legacy_ss","protocol":"shadowsocks","settings":{"servers":[{"address":"192.0.2.1","port":8388,"method":"aes-128-gcm","password":"x"}]}}`
const legacySocks = `{"tag":"legacy_socks","protocol":"socks","settings":{"servers":[{"address":"192.0.2.2","port":1080}]}}`
const flatSocks = `{"tag":"flat_socks","protocol":"socks","settings":{"address":"192.0.2.3","port":1080}}`

func TestCustomRouteSkipsRuleWhenOutboundFails(t *testing.T) {
	info := &panel.NodeInfo{Tag: "node", Common: &panel.CommonNode{Routes: []panel.Route{
		routeWith("route", legacySS, "domain:gemini.google.com"),
		routeWith("route_ip", legacySocks, "192.0.2.0/24"),
		routeWith("default_out", legacySS),
		routeWith("route", flatSocks, "domain:example.com"),
		// A second rule may reuse an outbound that already exists.
		routeWith("route_ip", flatSocks, "198.51.100.0/24"),
	}}}
	_, outbounds, routerCfg, err := GetCustomConfig([]*panel.NodeInfo{info})
	if err != nil {
		t.Fatalf("a bad panel outbound must not stop the node: %v", err)
	}
	obs, rules := outboundTags(outbounds), ruleTags(routerCfg)
	for _, tag := range []string{"legacy_ss", "legacy_socks"} {
		if obs[tag] || rules[tag] != 0 {
			t.Fatalf("%s: outbound=%v rules=%d, want neither", tag, obs[tag], rules[tag])
		}
	}
	if !obs["flat_socks"] || rules["flat_socks"] != 2 {
		t.Fatalf("flat_socks: outbound=%v rules=%d, want outbound and 2 rules", obs["flat_socks"], rules["flat_socks"])
	}
	for tag := range rules {
		if !obs[tag] {
			t.Fatalf("rule points at missing outbound %q", tag)
		}
	}

	// The core starts with the remaining rules.
	v := New(conf.New())
	if err := v.Start([]*panel.NodeInfo{info}); err != nil {
		t.Fatalf("core start: %v", err)
	}
	if v.ohm.GetHandler("flat_socks") == nil || v.ohm.GetHandler("legacy_ss") != nil {
		t.Fatal("unexpected outbound handlers after start")
	}
	if err := v.Close(); err != nil {
		t.Fatalf("core close: %v", err)
	}
}
