package node

import (
	"context"
	"errors"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
	panel "github.com/wyx2685/v2node/api/v2board"
)

// backlog holds traffic already drained from the core's counters that still
// has to reach the panel, by user ID.
type backlog struct {
	mu    sync.Mutex
	users map[int]panel.UserTraffic
}

func (b *backlog) add(list []panel.UserTraffic) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.users == nil {
		b.users = make(map[int]panel.UserTraffic, len(list))
	}
	for _, t := range list {
		sum := b.users[t.UID]
		sum.UID = t.UID
		sum.Upload += t.Upload
		sum.Download += t.Download
		b.users[t.UID] = sum
	}
}

func (b *backlog) take() []panel.UserTraffic {
	b.mu.Lock()
	defer b.mu.Unlock()
	list := make([]panel.UserTraffic, 0, len(b.users))
	for _, t := range b.users {
		list = append(list, t)
	}
	b.users = nil
	return list
}

// pushBacklog sends everything that is waiting. It keeps the batch for the
// next push when the panel certainly did not accept it. A batch the panel may
// have accepted is dropped, because sending it again could bill users twice.
func (c *Controller) pushBacklog(ctx context.Context) (sent int, err error) {
	batch := c.backlog.take()
	if len(batch) == 0 {
		return 0, nil
	}
	if err := sendTraffic(ctx, c.apiClient, batch); err != nil {
		if !errors.Is(err, panel.ErrTrafficMaybeAccepted) {
			c.backlog.add(batch)
		}
		return 0, err
	}
	return len(batch), nil
}

// AdoptTraffic takes over what the closed nodes in old could not report, so a
// reload does not need the panel. Nodes that no longer exist keep theirs.
func (n *Node) AdoptTraffic(old *Node) {
	old.mu.Lock()
	defer old.mu.Unlock()
	for _, from := range old.closed {
		for _, to := range n.controllers {
			if to.conf.APIHost == from.conf.APIHost && to.conf.NodeID == from.conf.NodeID {
				to.backlog.add(from.backlog.take())
				break
			}
		}
	}
}

// FlushTraffic makes one attempt to report what closed nodes left behind.
func (n *Node) FlushTraffic(timeout time.Duration) {
	n.mu.Lock()
	closed := n.closed
	n.closed = nil
	n.mu.Unlock()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var wg sync.WaitGroup
	for _, c := range closed {
		wg.Go(func() {
			if _, err := c.pushBacklog(ctx); err != nil {
				log.WithError(err).WithField("tag", c.tag).Error("Report remaining user traffic failed")
			}
		})
	}
	wg.Wait()
}
