package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	_ "net/http/pprof"
	"os"
	"os/signal"
	"runtime"
	"strings"
	"syscall"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/spf13/cobra"
	"github.com/wyx2685/v2node/common/instance"
	"github.com/wyx2685/v2node/conf"
	"github.com/wyx2685/v2node/core"
	"github.com/wyx2685/v2node/limiter"
	"github.com/wyx2685/v2node/node"
	"github.com/wyx2685/v2node/report"
)

var (
	config string
	watch  bool
)

var serverCommand = cobra.Command{
	Use:   "server",
	Short: "Run v2node server",
	RunE:  serverHandle,
	Args:  cobra.NoArgs,
}

func init() {
	serverCommand.PersistentFlags().
		StringVarP(&config, "config", "c",
			instance.ConfigDir()+"/config.json", "config file path")
	serverCommand.PersistentFlags().
		BoolVarP(&watch, "watch", "w",
			true, "watch file path change")
	command.AddCommand(&serverCommand)
}

func serverHandle(_ *cobra.Command, _ []string) (result error) {
	c := conf.New()
	err := c.LoadFromPath(config)
	log.SetFormatter(&log.TextFormatter{
		DisableTimestamp: true,
		DisableQuote:     true,
		PadLevelText:     false,
	})
	if err != nil {
		return fmt.Errorf("Load config file failed: %w", err)
	}
	if c.NodeConfigs == nil {
		return fmt.Errorf("missing Nodes array in %s", config)
	}
	configureLog(c)
	// Enable pprof if configured
	if c.PprofPort != 0 {
		go func() {
			log.Infof("Starting pprof server on :%d", c.PprofPort)
			if err := http.ListenAndServe(fmt.Sprintf("127.0.0.1:%d", c.PprofPort), nil); err != nil {
				log.WithField("err", err).Error("pprof server failed")
			}
		}()
	}
	//init limiter
	limiter.Init()
	//get node info
	nodes, err := node.New(c.NodeConfigs)
	if err != nil {
		return fmt.Errorf("Get node info failed: %w", err)
	}
	log.Info("Got nodes info from server")
	//core
	var reloadCh = make(chan struct{}, 1)
	v2core := core.New(c)
	v2core.ReloadCh = reloadCh
	err = v2core.Start(nodes.NodeInfos)
	if err != nil {
		return fmt.Errorf("Start core failed: %w", err)
	}
	defer func() {
		if v2core != nil {
			result = errors.Join(result, stopServer(nodes.Close, v2core.Close, shutdownTimeout))
		}
		nodes.FlushTraffic(flushTimeout)
	}()
	//node
	err = nodes.Start(c.NodeConfigs, v2core)
	if err != nil {
		return fmt.Errorf("Run nodes failed: %w", err)
	}
	log.Info("Nodes started")
	// MosVPN: the telemetry the admin node table shows, and the channel the panel
	// uses to hand this node work — the reply to each report carries any pending
	// command, so the node needs no inbound port.
	report.Start(config)
	// Kept apart from reloadCh, which a reload empties.
	configCh := make(chan struct{}, 1)
	if watch {
		// On file change, just signal reload; do not run reload concurrently here
		err = c.Watch(config, func() {
			select {
			case configCh <- struct{}{}:
			default: // drop if a reload is already queued
			}
		})
		if err != nil {
			return fmt.Errorf("start watch failed: %w", err)
		}
	}
	// clear memory
	runtime.GC()

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()
	var retry <-chan time.Time
	nodeRetry := time.NewTicker(nodeRetryInterval)
	defer nodeRetry.Stop()

	for {
		select {
		case <-ctx.Done():
			log.Info("收到退出信号，正在关闭程序...")
			return nil
		case <-retry:
		case <-reloadCh:
		case <-configCh:
		case <-nodeRetry.C:
			if !nodes.HasFailed() || !nodes.RetryFailed(ctx, v2core) {
				continue
			}
		}
		retry = nil
		if err := reload(ctx, config, &nodes, &v2core); err != nil {
			if v2core == nil {
				return fmt.Errorf("restart failed: %w", err)
			}
			log.WithError(err).Error("Reload failed, keeping current nodes and retrying in 30s")
			retry = time.After(30 * time.Second)
		}
	}
}

const (
	shutdownTimeout   = 30 * time.Second
	flushTimeout      = 5 * time.Second
	nodeRetryInterval = 30 * time.Second
)

// Use one budget for all nodes. A stuck callback must never run against a
// closed core. On timeout the caller exits instead of starting a second core.
func stopServer(stopNodes, stopCore func() error, timeout time.Duration) error {
	done := make(chan error, 1)
	go func() {
		nodeErr := stopNodes()
		done <- errors.Join(nodeErr, stopCore())
	}()
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case err := <-done:
		return err
	case <-timer.C:
		return fmt.Errorf("shutdown exceeded %s", timeout)
	}
}

func configureLog(c *conf.Conf) {
	var output io.Writer = os.Stderr
	switch strings.ToLower(c.LogConfig.Level) {
	case "none", "":
		log.SetLevel(log.PanicLevel)
		output = io.Discard
	case "debug":
		log.SetLevel(log.DebugLevel)
	case "info":
		log.SetLevel(log.InfoLevel)
	case "warn", "warning":
		log.SetLevel(log.WarnLevel)
	case "error":
		log.SetLevel(log.ErrorLevel)
	default:
		log.SetLevel(log.WarnLevel)
	}
	if c.LogConfig.Output == "none" {
		output = io.Discard
	}
	if output != io.Discard && c.LogConfig.Output != "" {
		f, err := os.OpenFile(c.LogConfig.Output, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
		if err != nil {
			log.WithError(err).Error("Open log file failed, using stderr")
		} else {
			output = f
		}
	}
	old, _ := log.StandardLogger().Out.(*os.File)
	log.SetOutput(output)
	if old != nil && old != os.Stdout && old != os.Stderr {
		_ = old.Close()
	}
}

func reload(ctx context.Context, config string, nodes **node.Node, v2core **core.V2Core) error {
	// Resolve the new config and panel data before interrupting live traffic.
	newConf := conf.New()
	if err := newConf.LoadFromPath(config); err != nil {
		return err
	}
	if newConf.NodeConfigs == nil {
		return fmt.Errorf("missing Nodes array in %s", config)
	}
	newNodes, err := node.NewContext(ctx, newConf.NodeConfigs)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	oldCore := *v2core
	// From this point the old instance can no longer serve. Propagate
	// startup failures to the service manager instead of retrying in place.
	*v2core = nil
	if err := stopServer((*nodes).Close, oldCore.Close, shutdownTimeout); err != nil {
		return err
	}
	// A panel change shared by several nodes makes each of them ask for a
	// reload. This one covers them all: the old monitors have ended, and the
	// new ones compare the panel with the data fetched above.
	select {
	case <-oldCore.ReloadCh:
	default:
	}
	configureLog(newConf)
	newCore := core.New(newConf)
	// Reattach reload channel
	newCore.ReloadCh = oldCore.ReloadCh
	if err := newCore.Start(newNodes.NodeInfos); err != nil {
		return errors.Join(err, newCore.Close())
	}

	if err := newNodes.Start(newConf.NodeConfigs, newCore); err != nil {
		return errors.Join(err, stopServer(newNodes.Close, newCore.Close, shutdownTimeout))
	}

	newNodes.AdoptTraffic(*nodes)
	// Only nodes that left the config still have something to report.
	(*nodes).FlushTraffic(flushTimeout)
	*nodes = newNodes
	*v2core = newCore

	runtime.GC()
	return nil
}
