package core

import (
	"encoding/json"
	"fmt"
	"net"
	"slices"
	"strings"

	log "github.com/sirupsen/logrus"
	panel "github.com/wyx2685/v2node/api/v2board"
	"github.com/xtls/xray-core/app/dns"
	"github.com/xtls/xray-core/app/router"
	xnet "github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/core"
	coreConf "github.com/xtls/xray-core/infra/conf"
)

// hasPublicIPv6 checks if the machine has a public IPv6 address
func hasPublicIPv6() bool {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return false
	}
	for _, addr := range addrs {
		ipNet, ok := addr.(*net.IPNet)
		if !ok {
			continue
		}
		ip := ipNet.IP
		// Check if it's IPv6, not loopback, not link-local, not private/ULA
		if ip.To4() == nil && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsPrivate() {
			return true
		}
	}
	return false
}

func hasOutboundWithTag(list []*core.OutboundHandlerConfig, tag string) bool {
	for _, o := range list {
		if o != nil && o.Tag == tag {
			return true
		}
	}
	return false
}

// addCustomOutbound builds a panel outbound unless its tag already exists.
// It reports false when the build fails.
func addCustomOutbound(list []*core.OutboundHandlerConfig, outbound *coreConf.OutboundDetourConfig) ([]*core.OutboundHandlerConfig, bool) {
	if hasOutboundWithTag(list, outbound.Tag) {
		return list, true
	}
	built, err := outbound.Build()
	if err != nil {
		log.WithError(err).WithField("outbound", outbound.Tag).Error("Failed to build outbound, skipping its route rule")
		return list, false
	}
	return append(list, built), true
}

// customConfig holds what the panel routes add to the core. The first DNS
// server, router rule and three outbounds are built in, the rest is remote.
type customConfig struct {
	dns       *coreConf.DNSConfig
	outbounds []*core.OutboundHandlerConfig
	router    *coreConf.RouterConfig
}

const builtinOutbounds = 3

func (c *customConfig) build() (*dns.Config, []*core.OutboundHandlerConfig, *router.Config, error) {
	dnsConfig, err := c.dns.Build()
	if err != nil {
		return nil, nil, nil, err
	}
	routerConfig, err := c.router.Build()
	if err != nil {
		return nil, nil, nil, err
	}
	return dnsConfig, c.outbounds, routerConfig, nil
}

// usable returns a copy without the panel items that check rejects. Each item
// is checked on its own, so this only runs after the full config has failed.
func (c *customConfig) usable(check func(*customConfig) error) *customConfig {
	base := func() *customConfig {
		dns, router := *c.dns, *c.router
		dns.Servers = slices.Clone(c.dns.Servers[:1])
		router.RuleList = slices.Clone(c.router.RuleList[:1])
		return &customConfig{&dns, slices.Clone(c.outbounds[:builtinOutbounds]), &router}
	}
	out := base()
	for _, server := range c.dns.Servers[1:] {
		try := base()
		try.dns.Servers = append(try.dns.Servers, server)
		if err := check(try); err != nil {
			ReportFault("Skipping a DNS rule from the panel", err)
			continue
		}
		out.dns.Servers = append(out.dns.Servers, server)
	}
	for _, outbound := range c.outbounds[builtinOutbounds:] {
		try := base()
		try.outbounds = append(try.outbounds, outbound)
		if err := check(try); err != nil {
			ReportFault(fmt.Sprintf("Skipping outbound %q from the panel", outbound.Tag), err)
			continue
		}
		out.outbounds = append(out.outbounds, outbound)
	}
	for _, raw := range c.router.RuleList[1:] {
		var target struct {
			OutboundTag string `json:"outboundTag"`
		}
		_ = json.Unmarshal(raw, &target)
		// Without its outbound, a rule would drop everything it matches.
		if !hasOutboundWithTag(out.outbounds, target.OutboundTag) {
			continue
		}
		try := base()
		try.router.RuleList = append(try.router.RuleList, raw)
		if err := check(try); err != nil {
			ReportFault("Skipping a route rule from the panel", err)
			continue
		}
		out.router.RuleList = append(out.router.RuleList, raw)
	}
	return out
}

func GetCustomConfig(infos []*panel.NodeInfo) (*dns.Config, []*core.OutboundHandlerConfig, *router.Config, error) {
	return collectCustomConfig(infos).build()
}

func collectCustomConfig(infos []*panel.NodeInfo) *customConfig {
	//dns
	queryStrategy := "UseIPv4v6"
	if !hasPublicIPv6() {
		queryStrategy = "UseIPv4"
	}
	coreDnsConfig := &coreConf.DNSConfig{
		Servers: []*coreConf.NameServerConfig{
			{
				Address: &coreConf.Address{
					Address: xnet.ParseAddress("localhost"),
				},
			},
		},
		QueryStrategy: queryStrategy,
	}
	//outbound
	defaultoutbound, _ := buildDefaultOutbound()
	coreOutboundConfig := append([]*core.OutboundHandlerConfig{}, defaultoutbound)
	block, _ := buildBlockOutbound()
	coreOutboundConfig = append(coreOutboundConfig, block)
	dns, _ := buildDnsOutbound()
	coreOutboundConfig = append(coreOutboundConfig, dns)

	//route
	domainStrategy := "AsIs"
	dnsRule, _ := json.Marshal(map[string]interface{}{
		"port":        "53",
		"network":     "udp",
		"outboundTag": "dns_out",
	})
	coreRouterConfig := &coreConf.RouterConfig{
		RuleList:       []json.RawMessage{dnsRule},
		DomainStrategy: &domainStrategy,
	}

	for _, info := range infos {
		if len(info.Common.Routes) == 0 {
			continue
		}
		for _, route := range info.Common.Routes {
			switch route.Action {
			case "dns":
				if route.ActionValue == nil {
					continue
				}
				server := &coreConf.NameServerConfig{
					Address: &coreConf.Address{
						Address: xnet.ParseAddress(*route.ActionValue),
					},
				}
				if len(route.Match) != 0 {
					server.Domains = route.Match
					server.SkipFallback = true
				}
				coreDnsConfig.Servers = append(coreDnsConfig.Servers, server)
			case "block":
				rule := map[string]interface{}{
					"inboundTag":  info.Tag,
					"domain":      route.Match,
					"outboundTag": "block",
				}
				rawRule, err := json.Marshal(rule)
				if err != nil {
					continue
				}
				coreRouterConfig.RuleList = append(coreRouterConfig.RuleList, rawRule)
			case "block_ip":
				rule := map[string]interface{}{
					"inboundTag":  info.Tag,
					"ip":          route.Match,
					"outboundTag": "block",
				}
				rawRule, err := json.Marshal(rule)
				if err != nil {
					continue
				}
				coreRouterConfig.RuleList = append(coreRouterConfig.RuleList, rawRule)
			case "block_port":
				rule := map[string]interface{}{
					"inboundTag":  info.Tag,
					"port":        strings.Join(route.Match, ","),
					"outboundTag": "block",
				}
				rawRule, err := json.Marshal(rule)
				if err != nil {
					continue
				}
				coreRouterConfig.RuleList = append(coreRouterConfig.RuleList, rawRule)
			case "protocol":
				rule := map[string]interface{}{
					"inboundTag":  info.Tag,
					"protocol":    route.Match,
					"outboundTag": "block",
				}
				rawRule, err := json.Marshal(rule)
				if err != nil {
					continue
				}
				coreRouterConfig.RuleList = append(coreRouterConfig.RuleList, rawRule)
			case "route":
				if route.ActionValue == nil {
					continue
				}
				outbound := &coreConf.OutboundDetourConfig{}
				err := json.Unmarshal([]byte(*route.ActionValue), outbound)
				if err != nil {
					continue
				}
				rule := map[string]interface{}{
					"inboundTag":  info.Tag,
					"domain":      route.Match,
					"outboundTag": outbound.Tag,
				}
				// A rule whose outbound failed to build would drop all matching
				// traffic. Skip both so that traffic takes the default route.
				var ok bool
				if coreOutboundConfig, ok = addCustomOutbound(coreOutboundConfig, outbound); !ok {
					continue
				}
				rawRule, err := json.Marshal(rule)
				if err != nil {
					continue
				}
				coreRouterConfig.RuleList = append(coreRouterConfig.RuleList, rawRule)
			case "route_ip":
				if route.ActionValue == nil {
					continue
				}
				outbound := &coreConf.OutboundDetourConfig{}
				err := json.Unmarshal([]byte(*route.ActionValue), outbound)
				if err != nil {
					continue
				}
				rule := map[string]interface{}{
					"inboundTag":  info.Tag,
					"ip":          route.Match,
					"outboundTag": outbound.Tag,
				}
				// A rule whose outbound failed to build would drop all matching
				// traffic. Skip both so that traffic takes the default route.
				var ok bool
				if coreOutboundConfig, ok = addCustomOutbound(coreOutboundConfig, outbound); !ok {
					continue
				}
				rawRule, err := json.Marshal(rule)
				if err != nil {
					continue
				}
				coreRouterConfig.RuleList = append(coreRouterConfig.RuleList, rawRule)
			case "default_out":
				if route.ActionValue == nil {
					continue
				}
				outbound := &coreConf.OutboundDetourConfig{}
				err := json.Unmarshal([]byte(*route.ActionValue), outbound)
				if err != nil {
					continue
				}
				rule := map[string]interface{}{
					"inboundTag":  info.Tag,
					"network":     "tcp,udp",
					"outboundTag": outbound.Tag,
				}
				// A rule whose outbound failed to build would drop all matching
				// traffic. Skip both so that traffic takes the default route.
				var ok bool
				if coreOutboundConfig, ok = addCustomOutbound(coreOutboundConfig, outbound); !ok {
					continue
				}
				rawRule, err := json.Marshal(rule)
				if err != nil {
					continue
				}
				coreRouterConfig.RuleList = append(coreRouterConfig.RuleList, rawRule)
			default:
				continue
			}
		}
	}
	return &customConfig{dns: coreDnsConfig, outbounds: coreOutboundConfig, router: coreRouterConfig}
}
