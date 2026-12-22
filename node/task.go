package node

import (
	"context"
	"errors"
	"time"

	log "github.com/sirupsen/logrus"
	panel "github.com/wyx2685/v2node/api/v2board"
	"github.com/wyx2685/v2node/common/task"
	vCore "github.com/wyx2685/v2node/core"
)

func (c *Controller) startTasks(node *panel.NodeInfo) {
	// fetch node info task
	c.nodeInfoMonitorPeriodic = &task.Task{
		Name:     "nodeInfoMonitor",
		Interval: node.PullInterval,
		Execute:  c.nodeInfoMonitor,
		ReloadCh: c.server.ReloadCh,
	}
	// fetch user list task
	c.userReportPeriodic = &task.Task{
		Name:     "reportUserTrafficTask",
		Interval: node.PushInterval,
		Execute:  c.reportUserTrafficTask,
		ReloadCh: c.server.ReloadCh,
	}
	log.WithField("tag", c.tag).Info("Start monitor node status")
	// delay to start nodeInfoMonitor
	_ = c.nodeInfoMonitorPeriodic.Start(false)
	log.WithField("tag", c.tag).Info("Start report node status")
	_ = c.userReportPeriodic.Start(false)
	if node.Security == panel.Tls {
		switch c.info.Common.CertInfo.CertMode {
		case "none", "", "file", "self", "remote":
		default:
			c.renewCertPeriodic = &task.Task{
				Name:     "renewCertTask",
				Interval: time.Hour * 24,
				Execute:  c.renewCertTask,
				ReloadCh: c.server.ReloadCh,
			}
			log.WithField("tag", c.tag).Info("Start renew cert")
			// delay to start renewCert
			_ = c.renewCertPeriodic.Start(true)
		}
	}
}

func (c *Controller) nodeInfoMonitor(ctx context.Context) (err error) {
	// get node info
	newN, err := c.apiClient.GetNodeInfo(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		log.WithFields(log.Fields{
			"tag": c.tag,
			"err": err,
		}).Error("Get node info failed")
		return nil
	}
	if newN != nil {
		log.WithFields(log.Fields{
			"tag": c.tag,
		}).Error("Got new node info, reload")
		if c.server.ReloadCh != nil {
			select {
			case c.server.ReloadCh <- struct{}{}:
			default:
			}
		} else {
			log.Panic("Reload failed")
		}
	}
	log.WithField("tag", c.tag).Debug("Node info no change")

	// get user info
	newU, err := c.apiClient.GetUserList(ctx)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return err
		}
		log.WithFields(log.Fields{
			"tag": c.tag,
			"err": err,
		}).Error("Get user list failed")
		return nil
	}
	// A cached 304 leaves the list unchanged. A non-nil [] must reach
	// compareUserList even when the optional device-count API is down.
	if len(newU) > 0 || (newU == nil && len(c.userList) > 0) {
		newA, err := c.apiClient.GetUserAlive(ctx)
		if err != nil {
			if newU != nil {
				c.apiClient.ResetUserETag()
			}
			if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
				return err
			}
			log.WithError(err).WithField("tag", c.tag).Error("Get alive list failed")
			return nil
		}
		if newA != nil {
			c.limiter.UpdateAliveList(newA)
		}
	}
	if newU == nil {
		return nil
	}
	c.applyUserList(newU)
	return nil
}

// applyUserList moves the node to the panel's list. c.userList always records
// what the core really holds, so after a failure the next list is compared
// with the actual state and the remaining users still get in or out.
func (c *Controller) applyUserList(newU []panel.UserInfo) {
	deleted, added, modified := compareUserList(c.userList, newU)
	wantDeleted, wantAdded := deleted, added
	var err error
	if len(deleted) > 0 {
		// have deleted users
		deleted, err = c.server.DelUsers(deleted, c.tag, c.info)
		if err != nil {
			log.WithFields(log.Fields{
				"tag": c.tag,
				"err": err,
			}).Error("Delete users failed")
		}
	}
	if len(deleted) < len(wantDeleted) {
		c.apiClient.ResetUserETag()
	}
	if len(added) > 0 {
		// have added users
		added, err = c.server.AddUsers(&vCore.AddUsersParams{
			Tag:      c.tag,
			NodeInfo: c.info,
			Users:    added,
		})
		if err != nil {
			// Try the whole list again. Records rejected one by one stay out
			// until the panel changes the list.
			c.apiClient.ResetUserETag()
			log.WithFields(log.Fields{
				"tag": c.tag,
				"err": err,
			}).Error("Add users failed")
		}
	}
	if len(added) > 0 || len(deleted) > 0 || len(modified) > 0 {
		// update Limiter
		c.limiter.UpdateUser(c.tag, added, deleted, modified)
	}
	missing, present := subtractUsers(wantAdded, added), subtractUsers(wantDeleted, deleted)
	c.userList = append(subtractUsers(newU, missing), present...)
	log.WithField("tag", c.tag).Infof("%d user deleted, %d user added, %d user modified", len(deleted), len(added), len(modified))
}

// subtractUsers returns the users in list whose UUID is not in remove.
func subtractUsers(list, remove []panel.UserInfo) []panel.UserInfo {
	if len(remove) == 0 {
		return list
	}
	skip := make(map[string]struct{}, len(remove))
	for _, u := range remove {
		skip[u.Uuid] = struct{}{}
	}
	rest := make([]panel.UserInfo, 0, len(list))
	for _, u := range list {
		if _, ok := skip[u.Uuid]; !ok {
			rest = append(rest, u)
		}
	}
	return rest
}
