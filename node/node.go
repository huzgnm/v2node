package node

import (
	"context"
	"errors"
	"fmt"

	panel "github.com/wyx2685/v2node/api/v2board"
	"github.com/wyx2685/v2node/conf"
	"github.com/wyx2685/v2node/core"
	"golang.org/x/sync/errgroup"
)

type Node struct {
	controllers []*Controller
	NodeInfos   []*panel.NodeInfo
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

func (n *Node) Start(nodes []conf.NodeConfig, core *core.V2Core) error {
	for i, node := range nodes {
		err := n.controllers[i].Start(core)
		if err != nil {
			return fmt.Errorf("start node controller [%s-%d] error: %s",
				node.APIHost,
				node.NodeID,
				err)
		}
	}
	return nil
}

func (n *Node) Close() error {
	var errs []error
	for _, c := range n.controllers {
		if err := c.Close(); err != nil {
			errs = append(errs, err)
		}
	}
	n.controllers = nil
	return errors.Join(errs...)
}
