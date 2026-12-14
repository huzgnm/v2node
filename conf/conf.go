package conf

import (
	"fmt"

	"github.com/spf13/viper"
)

const DefaultLogLevel = "none"
const DefaultNodeRetryCount = 1
const DefaultNodeTimeout = 15

type Conf struct {
	LogConfig   LogConfig    `mapstructure:"Log"`
	NodeConfigs []NodeConfig `mapstructure:"Nodes"`
	PprofPort   int          `mapstructure:"PprofPort"`
}

type LogConfig struct {
	Level  string `mapstructure:"Level"`
	Output string `mapstructure:"Output"`
	Access string `mapstructure:"Access"`
}

type NodeConfig struct {
	APIHost    string `mapstructure:"ApiHost"`
	NodeID     int    `mapstructure:"NodeID"`
	Key        string `mapstructure:"ApiKey"`
	Timeout    int    `mapstructure:"Timeout"`
	RetryCount *int   `mapstructure:"RetryCount"`
	// Per-node key for the MosVPN heartbeat. The panel puts it in the install
	// command; the shared ApiKey only proves "a node of this panel", not which.
	MosvpnKey string `mapstructure:"MosvpnKey"`
}

func New() *Conf {
	return &Conf{
		LogConfig: LogConfig{
			Level:  DefaultLogLevel,
			Output: "",
			Access: "none",
		},
	}
}

func (p *Conf) LoadFromPath(filePath string) error {
	v := viper.New()
	v.SetConfigFile(filePath)
	if err := v.ReadInConfig(); err != nil {
		return fmt.Errorf("read config file error: %s", err)
	}
	if err := v.Unmarshal(p); err != nil {
		return fmt.Errorf("unmarshal config error: %s", err)
	}
	// A panel update replaces only the binary. Match the old installer's
	// complete block before defaults can make a partial override look identical.
	logBlock := v.GetStringMap("Log")
	if len(logBlock) == 3 && logBlock["level"] == "warning" &&
		logBlock["output"] == "" && logBlock["access"] == "none" {
		p.LogConfig.Level = DefaultLogLevel
	}
	// Keep existing file-only configurations working when no level was set.
	if !v.IsSet("Log.Level") && (p.LogConfig.Output != "" && p.LogConfig.Output != "none" ||
		p.LogConfig.Access != "" && p.LogConfig.Access != "none") {
		p.LogConfig.Level = "info"
	}
	if p.LogConfig.Level == "" {
		p.LogConfig.Level = DefaultLogLevel
	}
	// Viper can decode an empty string as an empty slice. Only a real
	// empty array requests idle mode when the last node is removed.
	if len(p.NodeConfigs) == 0 {
		nodes, ok := v.Get("Nodes").([]any)
		if !ok || len(nodes) != 0 {
			p.NodeConfigs = nil
		} else {
			p.NodeConfigs = []NodeConfig{}
		}
	}
	for i := range p.NodeConfigs {
		if p.NodeConfigs[i].RetryCount == nil {
			p.NodeConfigs[i].RetryCount = intPtr(DefaultNodeRetryCount)
		}
	}
	return nil
}

func intPtr(v int) *int {
	return &v
}
