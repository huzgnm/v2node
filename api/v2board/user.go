package panel

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptrace"
	"slices"
	"strings"
	"sync/atomic"

	"encoding/json/v2"

	log "github.com/sirupsen/logrus"
	"github.com/vmihailenco/msgpack/v5"
)

type OnlineUser struct {
	UID int
	IP  string
}

type UserInfo struct {
	Id          int    `json:"id" msgpack:"id"`
	Uuid        string `json:"uuid" msgpack:"uuid"`
	SpeedLimit  int    `json:"speed_limit" msgpack:"speed_limit"`
	DeviceLimit int    `json:"device_limit" msgpack:"device_limit"`
}

type UserListBody struct {
	Users []UserInfo `json:"users" msgpack:"users"`
}

type AliveMap struct {
	Alive map[int]int `json:"alive"`
}

// GetUserList returns nil only for a cached 304. A non-nil empty slice is
// an authoritative snapshot and revokes the last users on the node.
func (c *Client) GetUserList(ctx context.Context) ([]UserInfo, error) {
	const path = "/api/v1/server/UniProxy/user"
	r, err := c.client.R().
		SetContext(ctx).
		SetHeader("If-None-Match", c.userEtag).
		SetHeader("X-Response-Format", "msgpack").
		SetDoNotParseResponse(true).
		Get(path)
	if err != nil {
		return nil, panelRequestError(err)
	}
	if r == nil || r.RawResponse == nil {
		return nil, fmt.Errorf("received nil response or raw response")
	}
	defer r.RawResponse.Body.Close()

	if r.StatusCode() == http.StatusNotModified && c.userEtag != "" {
		return nil, nil
	}
	if r.StatusCode() != http.StatusOK {
		return nil, fmt.Errorf("get user list: http %d", r.StatusCode())
	}
	userlist := &UserListBody{}
	if strings.Contains(r.Header().Get("Content-Type"), "application/x-msgpack") {
		decoder := msgpack.NewDecoder(r.RawResponse.Body)
		if err := decoder.Decode(userlist); err != nil {
			return nil, fmt.Errorf("decode user list error: %w", err)
		}
		if _, err := decoder.PeekCode(); err != io.EOF {
			return nil, errors.New("expected a single MessagePack user list")
		}
	} else if err := json.UnmarshalRead(r.RawResponse.Body, userlist); err != nil {
		return nil, fmt.Errorf("decode user list error: %w", err)
	}
	if userlist.Users == nil {
		return nil, errors.New("missing users array")
	}
	seen := make(map[string]struct{}, len(userlist.Users))
	users := slices.DeleteFunc(userlist.Users, func(u UserInfo) bool {
		if u.Id <= 0 || strings.TrimSpace(u.Uuid) == "" {
			return true
		}
		// The UUID identifies the user on the node. Keep its first record.
		_, dup := seen[u.Uuid]
		seen[u.Uuid] = struct{}{}
		return dup
	})
	if len(users) == 0 && len(userlist.Users) != 0 {
		return nil, fmt.Errorf("no valid users in %d records", len(userlist.Users))
	}
	if skipped := len(userlist.Users) - len(users); skipped > 0 {
		log.WithField("node_id", c.NodeId).Warnf("Skipped %d invalid user records", skipped)
	}
	c.userEtag = r.Header().Get("ETag")
	return users, nil
}

// ResetUserETag forces the next poll to retry a snapshot the controller
// could not apply. It runs on the same monitor as GetUserList.
func (c *Client) ResetUserETag() {
	c.userEtag = ""
}

// GetUserAlive will fetch the alive_ip count for users
func (c *Client) GetUserAlive(ctx context.Context) (map[int]int, error) {
	c.AliveMap = &AliveMap{}
	const path = "/api/v1/server/UniProxy/alivelist"
	r, err := c.client.R().
		SetContext(ctx).
		ForceContentType("application/json").
		Get(path)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, panelRequestError(err)
		}
		c.AliveMap.Alive = make(map[int]int)
		return c.AliveMap.Alive, nil
	}
	if r == nil || r.RawResponse == nil || r.StatusCode() >= 399 {
		c.AliveMap.Alive = make(map[int]int)
		return c.AliveMap.Alive, nil
	}
	defer r.RawResponse.Body.Close()
	if err := json.Unmarshal(r.Body(), c.AliveMap); err != nil {
		log.WithError(err).Warn("Invalid user alive list")
		c.AliveMap.Alive = make(map[int]int)
	}

	return c.AliveMap.Alive, nil
}

type UserTraffic struct {
	UID      int
	Upload   int64
	Download int64
}

// ErrTrafficMaybeAccepted marks a report whose outcome is unknown: the panel
// received it in full but did not answer in time.
var ErrTrafficMaybeAccepted = errors.New("the panel may have accepted the traffic")

// ReportUserTraffic reports the user traffic in a single attempt. The panel
// adds every report to the bill, so a report must only be sent again when it
// was certainly not accepted, that is unless ErrTrafficMaybeAccepted.
func (c *Client) ReportUserTraffic(ctx context.Context, userTraffic []UserTraffic) error {
	data := make(map[int][]int64, len(userTraffic))
	for i := range userTraffic {
		data[userTraffic[i].UID] = []int64{userTraffic[i].Upload, userTraffic[i].Download}
	}
	const path = "/api/v1/server/UniProxy/push"
	var sent atomic.Bool
	ctx = httptrace.WithClientTrace(ctx, &httptrace.ClientTrace{
		WroteRequest: func(info httptrace.WroteRequestInfo) {
			if info.Err == nil {
				sent.Store(true)
			}
		},
	})
	r, err := c.pushClient.R().
		SetContext(ctx).
		SetBody(data).
		ForceContentType("application/json").
		Post(path)
	if err != nil {
		err = panelRequestError(err)
		if sent.Load() {
			return fmt.Errorf("%w: %w", ErrTrafficMaybeAccepted, err)
		}
		return err
	}
	if r.IsSuccess() {
		return nil
	}
	err = fmt.Errorf("report user traffic: http %d", r.StatusCode())
	switch r.StatusCode() {
	// A proxy gave up waiting for a panel that did get the report. 520 and
	// 524 come from Cloudflare.
	case http.StatusRequestTimeout, http.StatusGatewayTimeout, 520, 524:
		return fmt.Errorf("%w: %w", ErrTrafficMaybeAccepted, err)
	}
	return err
}

func (c *Client) ReportNodeOnlineUsers(ctx context.Context, data *map[int][]string) error {
	const path = "/api/v1/server/UniProxy/alive"
	_, err := c.client.R().
		SetContext(ctx).
		SetBody(data).
		ForceContentType("application/json").
		Post(path)

	if err != nil {
		return err
	}

	return nil
}
