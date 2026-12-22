package node

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	panel "github.com/wyx2685/v2node/api/v2board"
	"github.com/wyx2685/v2node/conf"
	"github.com/wyx2685/v2node/core"
	"golang.org/x/sync/errgroup"
)

type Node struct {
	controllers []*Controller
	NodeInfos   []*panel.NodeInfo
	// failed nodes are down while the others serve, see RetryFailed.
	failed []*Controller

	mu     sync.Mutex
	closed []*Controller // after Close, for their unreported traffic
}

// At cold start no listener is available until every snapshot is ready.
// Limit concurrent panel requests per process, even on large installations.
const startupConcurrency = 4

func New(nodes []conf.NodeConfig) (*Node, error) {
	return prepareNodes(context.Background(), nodes, startupConcurrency)
}

func NewContext(ctx context.Context, nodes []conf.NodeConfig) (*Node, error) {
	// Reload keeps serving on the old core. Avoid a burst of panel requests.
	return prepareNodes(ctx, nodes, 1)
}

func prepareNodes(ctx context.Context, nodes []conf.NodeConfig, limit int) (*Node, error) {
	n := &Node{
		controllers: make([]*Controller, len(nodes)),
		NodeInfos:   make([]*panel.NodeInfo, len(nodes)),
	}
	group, work := errgroup.WithContext(ctx)
	group.SetLimit(limit)
	for i, node := range nodes {
		if work.Err() != nil {
			break
		}
		group.Go(func() error {
			// SetLimit may have blocked while another request failed.
			if err := work.Err(); err != nil {
				return err
			}
			p, err := panel.New(&node)
			if err != nil {
				return err
			}
			info, err := p.GetNodeInfo(work)
			if err != nil {
				return fmt.Errorf("get node %d config: %w", node.NodeID, err)
			}
			controller := NewController(p, &node, info)
			if err := controller.prepare(work); err != nil {
				return fmt.Errorf("prepare node %d: %w", node.NodeID, err)
			}
			n.controllers[i], n.NodeInfos[i] = controller, info
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return n, nil
}

// Start brings up every node it can. A node that cannot start, for example
// because its port is taken, must not stop the others on the machine: it is
// left for RetryFailed. Start only fails when no node came up.
func (n *Node) Start(nodes []conf.NodeConfig, server *core.V2Core) error {
	var errs []error
	n.failed = nil
	tags := make(map[string]bool, len(nodes))
	for i, node := range nodes {
		c := n.controllers[i]
		var err error
		if tags[c.info.Tag] {
			// Leave the first one alone. Trying again would not help.
			err = errors.New("the same node is configured twice")
		} else if err = c.Start(server); err != nil {
			n.failed = append(n.failed, c)
		}
		tags[c.info.Tag] = true
		if err != nil {
			errs = append(errs, fmt.Errorf("start node controller [%s-%d] error: %w",
				node.APIHost,
				node.NodeID,
				err))
		}
	}
	if len(errs) > 0 && len(errs) == len(nodes) {
		return errors.Join(errs...)
	}
	for _, err := range errs {
		core.ReportFault("A node is down, the others keep running", err)
	}
	return nil
}

// HasFailed reports whether some nodes still wait for RetryFailed.
func (n *Node) HasFailed() bool {
	return len(n.failed) > 0
}

// RetryFailed tries to start the nodes that are down. It returns true when the
// panel changed one of them, which takes a reload to apply. It must not run
// concurrently with Start or Close.
func (n *Node) RetryFailed(ctx context.Context, server *core.V2Core) (reload bool) {
	still := make([]*Controller, 0, len(n.failed))
	for i, c := range n.failed {
		info, err := c.apiClient.GetNodeInfo(ctx)
		changed := err == nil && info != nil
		if changed || ctx.Err() != nil {
			// Drop those that came up, they must not be started twice.
			n.failed = append(still, n.failed[i:]...)
			return changed
		}
		if time.Now().Before(c.retryAfter) {
			still = append(still, c)
			continue
		}
		// The user list may be old by now. The monitor refreshes it.
		if err := c.Start(server); err != nil {
			log.WithError(err).WithField("tag", c.tag).Error("Node is still down")
			still = append(still, c)
			continue
		}
		log.WithField("tag", c.tag).Info("Node is up again")
	}
	n.failed = still
	return false
}

func (n *Node) Close() error {
	var errs []error
	for _, c := range n.controllers {
		if err := c.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	n.mu.Lock()
	n.closed = n.controllers
	n.mu.Unlock()
	n.controllers = nil
	n.failed = nil
	return errors.Join(errs...)
}
