package core

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"

	panel "github.com/wyx2685/v2node/api/v2board"
	"github.com/wyx2685/v2node/conf"
	"github.com/xtls/xray-core/app/router"
	"github.com/xtls/xray-core/common/geodata"
	"github.com/xtls/xray-core/core"
	"google.golang.org/protobuf/proto"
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

func TestCoreStartsWithoutBadPanelRules(t *testing.T) {
	dir := t.TempDir()
	list, err := proto.Marshal(&geodata.GeoSiteList{Entry: []*geodata.GeoSite{{
		Code: "CN", Domain: []*geodata.Domain{{Type: geodata.Domain_Domain, Value: "example.cn"}},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "geosite.dat"), list, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("XRAY_LOCATION_ASSET", dir)
	const badKey = `{"tag":"bad_key","protocol":"shadowsocks","settings":{"address":"192.0.2.1","port":8388,"method":"2022-blake3-aes-128-gcm","password":"bad"}}`
	for name, bad := range map[string]panel.Route{
		"missing geosite list": routeWith("block", "", "geosite:not-in-this-file"),
		"invalid IP":           routeWith("block_ip", "", "1.2.3.4/99"),
		"invalid port":         routeWith("block_port", "", "abc"),
		"invalid regexp":       routeWith("block", "", "regexp:("),
		"outbound without tag": routeWith("route", `{"protocol":"freedom"}`, "domain:example.org"),
		"unusable outbound":    routeWith("default_out", badKey),
		"invalid DNS domain":   routeWith("dns", "192.0.2.53", "regexp:("),
	} {
		t.Run(name, func(t *testing.T) {
			infos := []*panel.NodeInfo{
				{Tag: "one", Common: &panel.CommonNode{Routes: []panel.Route{bad}}},
				{Tag: "two", Common: &panel.CommonNode{Routes: []panel.Route{
					routeWith("block", "", "geosite:cn"),
					routeWith("route", flatSocks, "domain:example.com"),
				}}},
			}
			v := New(conf.New())
			if err := v.Start(infos); err != nil {
				t.Fatalf("a bad rule stopped the core: %v", err)
			}
			defer v.Close()
			if v.ohm.GetHandler("flat_socks") == nil || v.ohm.GetHandler("bad_key") != nil {
				t.Fatal("unexpected outbounds")
			}
			good := collectCustomConfig(infos[1:])
			kept := collectCustomConfig(infos).usable(checkCustomConfig)
			if !reflect.DeepEqual(kept.router.RuleList, good.router.RuleList) || len(kept.dns.Servers) != 1 {
				t.Fatalf("kept rules %s, want %s", kept.router.RuleList, good.router.RuleList)
			}
		})
	}
}
