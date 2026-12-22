package core

import (
	"fmt"
	"os"
	"sync"

	log "github.com/sirupsen/logrus"
	panel "github.com/wyx2685/v2node/api/v2board"
	"github.com/wyx2685/v2node/conf"
	"github.com/wyx2685/v2node/core/app/dispatcher"
	_ "github.com/wyx2685/v2node/core/distro/all"
	"github.com/xtls/xray-core/app/proxyman"
	"github.com/xtls/xray-core/app/stats"
	"github.com/xtls/xray-core/common/serial"
	"github.com/xtls/xray-core/core"
	"github.com/xtls/xray-core/features/inbound"
	"github.com/xtls/xray-core/features/outbound"
	"github.com/xtls/xray-core/features/routing"
	coreConf "github.com/xtls/xray-core/infra/conf"
	"google.golang.org/protobuf/proto"
)

type AddUsersParams struct {
	Tag   string
	Users []panel.UserInfo
	*panel.NodeInfo
}

type V2Core struct {
	Config     *conf.Conf
	ReloadCh   chan struct{}
	access     sync.Mutex
	Server     *core.Instance
	users      *UserMap
	ihm        inbound.Manager
	ohm        outbound.Manager
	dispatcher *dispatcher.DefaultDispatcher
}

type UserMap struct {
	uidMap  map[string]int
	mapLock sync.RWMutex
}

// ReportFault records a fault the process survives. Logging is off by default,
// and an operator still needs to see why a rule or node is missing.
func ReportFault(msg string, err error) {
	if log.IsLevelEnabled(log.ErrorLevel) {
		log.WithError(err).Error(msg)
		return
	}
	fmt.Fprintf(os.Stderr, "%s: %v\n", msg, err)
}

func New(config *conf.Conf) *V2Core {
	core := &V2Core{
		Config: config,
		users: &UserMap{
			uidMap: make(map[string]int),
		},
	}
	return core
}

func (v *V2Core) Start(infos []*panel.NodeInfo) error {
	v.access.Lock()
	defer v.access.Unlock()
	server, err := getCore(v.Config, infos)
	if err != nil {
		return err
	}
	v.Server = server
	if err := v.Server.Start(); err != nil {
		return err
	}
	v.ihm = v.Server.GetFeature(inbound.ManagerType()).(inbound.Manager)
	v.ohm = v.Server.GetFeature(outbound.ManagerType()).(outbound.Manager)
	v.dispatcher = v.Server.GetFeature(routing.DispatcherType()).(*dispatcher.DefaultDispatcher)
	return nil
}

func (v *V2Core) Close() error {
	v.access.Lock()
	defer v.access.Unlock()
	v.Config = nil
	v.ihm = nil
	v.ohm = nil
	v.dispatcher = nil
	if v.Server == nil {
		return nil
	}
	err := v.Server.Close()
	if err != nil {
		return err
	}
	return nil
}

// getCore builds the instance for the panel's rules. A bad rule must not stop
// every node on the machine, so if the build fails it retries without the
// items that fail on their own.
func getCore(c *conf.Conf, infos []*panel.NodeInfo) (*core.Instance, error) {
	custom := collectCustomConfig(infos)
	server, err := newInstance(c, custom)
	if err != nil {
		ReportFault("Failed to create instance, checking the panel rules one by one", err)
		server, err = newInstance(c, custom.usable(checkCustomConfig))
	}
	if err != nil {
		return nil, fmt.Errorf("create core instance: %w", err)
	}
	log.Info("Xray Core Version: ", core.Version())
	return server, nil
}

func checkCustomConfig(custom *customConfig) error {
	server, err := newInstance(nil, custom)
	if err != nil {
		return err
	}
	return server.Close()
}

// newInstance builds an instance without starting it. A nil conf leaves the
// log app out, so checking a rule does not open the log files.
func newInstance(c *conf.Conf, custom *customConfig) (*core.Instance, error) {
	dnsConfig, outBoundConfig, routeConfig, err := custom.build()
	if err != nil {
		return nil, err
	}
	var apps []*serial.TypedMessage
	if c != nil {
		// Log Config
		coreLogConfig := &coreConf.LogConfig{
			LogLevel:  c.LogConfig.Level,
			AccessLog: c.LogConfig.Access,
			ErrorLog:  c.LogConfig.Output,
		}
		apps = append(apps, serial.ToTypedMessage(coreLogConfig.Build()))
	}
	// Inbound config
	var inBoundConfig []*core.InboundHandlerConfig

	// Policy config
	levelPolicyConfig := &coreConf.Policy{
		StatsUserUplink:   true,
		StatsUserDownlink: true,
		Handshake:         proto.Uint32(4),
		ConnectionIdle:    proto.Uint32(120),
		UplinkOnly:        proto.Uint32(2),
		DownlinkOnly:      proto.Uint32(4),
		BufferSize:        proto.Int32(128),
	}
	corePolicyConfig := &coreConf.PolicyConfig{}
	corePolicyConfig.Levels = map[uint32]*coreConf.Policy{0: levelPolicyConfig}
	policyConfig, _ := corePolicyConfig.Build()
	// Build Xray conf
	config := &core.Config{
		App: append(apps,
			serial.ToTypedMessage(&dispatcher.Config{}),
			serial.ToTypedMessage(&stats.Config{}),
			serial.ToTypedMessage(&proxyman.InboundConfig{}),
			serial.ToTypedMessage(&proxyman.OutboundConfig{}),
			serial.ToTypedMessage(policyConfig),
			serial.ToTypedMessage(dnsConfig),
			serial.ToTypedMessage(routeConfig),
		),
		Inbound:  inBoundConfig,
		Outbound: outBoundConfig,
	}
	return core.New(config)
}
