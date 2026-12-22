package node

import (
	"context"
	"errors"
	"fmt"
	"time"

	log "github.com/sirupsen/logrus"
	panel "github.com/wyx2685/v2node/api/v2board"
	"github.com/wyx2685/v2node/common/task"
	"github.com/wyx2685/v2node/conf"
	"github.com/wyx2685/v2node/core"
	"github.com/wyx2685/v2node/limiter"
)

type Controller struct {
	server                  *core.V2Core
	apiClient               *panel.Client
	tag                     string
	limiter                 *limiter.Limiter
	userList                []panel.UserInfo
	aliveMap                map[int]int
	conf                    *conf.NodeConfig
	info                    *panel.NodeInfo
	nodeInfoMonitorPeriodic *task.Task
	userReportPeriodic      *task.Task
	renewCertPeriodic       *task.Task
	backlog                 backlog
	retryAfter              time.Time // earliest next Start after a failed cert request
}

const certRetryInterval = 10 * time.Minute

// NewController return a Node controller with default parameters.
func NewController(api *panel.Client, conf *conf.NodeConfig, info *panel.NodeInfo) *Controller {
	controller := &Controller{
		apiClient: api,
		info:      info,
		conf:      conf,
	}
	return controller
}

// Fetch once before a reload stops the current listeners. Start uses this
// snapshot, including the ETag held by the same panel client.
func (c *Controller) prepare(ctx context.Context) error {
	// Validate the panel pair before teardown. Only Start may write files.
	if cert := c.info.Common.CertInfo; c.info.Security == panel.Tls && cert.CertMode == "remote" {
		if err := validateRemoteCert(cert); err != nil {
			return err
		}
	}
	users, err := c.apiClient.GetUserList(ctx)
	if err != nil {
		return fmt.Errorf("get user list error: %w", err)
	}
	if users == nil {
		return errors.New("missing initial user list")
	}
	var alive map[int]int
	if len(users) > 0 {
		alive, err = c.apiClient.GetUserAlive(ctx)
		if err != nil {
			c.apiClient.ResetUserETag()
			return fmt.Errorf("failed to get user alive list: %w", err)
		}
	}
	c.userList, c.aliveMap = users, alive
	return nil
}

// Start implement the Start() function of the service interface. On failure it
// leaves nothing behind in the core or limiter, so it can be called again.
func (c *Controller) Start(x *core.V2Core) (err error) {
	// Init Core
	c.server = x
	// First fetch Node Info
	node := c.info
	if node == nil {
		c.info, err = c.apiClient.GetNodeInfo(context.Background())
		if err != nil {
			return fmt.Errorf("get node info error: %s", err)
		}
		node = c.info
	}
	if c.userList == nil {
		if err := c.prepare(context.Background()); err != nil {
			return err
		}
	}
	c.tag = node.Tag

	// add limiter
	l := limiter.AddLimiter(c.info.Type, c.tag, c.userList, c.aliveMap)
	c.limiter = l
	inbound := false
	defer func() {
		if err == nil {
			return
		}
		if inbound {
			_ = c.server.DelNode(c.tag)
		}
		limiter.DeleteLimiter(c.tag)
		c.limiter = nil
	}()
	if node.Security == panel.Tls {
		err = c.requestCert()
		if err != nil {
			// Certificate authorities limit failed requests.
			c.retryAfter = time.Now().Add(certRetryInterval)
			return fmt.Errorf("request cert error: %s", err)
		}
	}
	// Add new tag
	err = c.server.AddNode(c.tag, node)
	if err != nil {
		return fmt.Errorf("add new node error: %s", err)
	}
	inbound = true
	added, err := c.server.AddUsers(&core.AddUsersParams{
		Tag:      c.tag,
		Users:    c.userList,
		NodeInfo: node,
	})
	if err != nil {
		return fmt.Errorf("add users error: %s", err)
	}
	l.UpdateUser(c.tag, nil, subtractUsers(c.userList, added), nil)
	c.userList = added
	log.WithField("tag", c.tag).Infof("Added %d new users", len(added))
	c.info = node
	c.startTasks(node)
	return nil
}

// Close implement the Close() function of the service interface
func (c *Controller) Close() error {
	if c.nodeInfoMonitorPeriodic != nil {
		c.nodeInfoMonitorPeriodic.Close()
	}
	if c.userReportPeriodic != nil {
		c.userReportPeriodic.Close()
	}
	if c.renewCertPeriodic != nil {
		c.renewCertPeriodic.Close()
	}
	if c.limiter == nil {
		return nil
	}
	limiter.DeleteLimiter(c.tag)
	err := c.server.DelNode(c.tag)
	// The reporting task has ended. Keep what was counted since its last run.
	rest, _ := c.server.GetUserTrafficSlice(c.tag, 0)
	c.backlog.add(rest)
	if err != nil {
		return fmt.Errorf("del node error: %s", err)
	}
	return nil
}
