package panel

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"time"

	"github.com/sirupsen/logrus"

	"github.com/go-resty/resty/v2"
	"github.com/wyx2685/v2node/conf"
)

// Panel is the interface for different panel's api.

type Client struct {
	client           *resty.Client
	pushClient       *resty.Client // see newPushClient
	APIHost          string
	Token            string
	NodeId           int
	nodeEtag         string
	userEtag         string
	responseBodyHash string
	UserList         *UserListBody
	AliveMap         *AliveMap
}

func New(c *conf.NodeConfig) (*Client, error) {
	client, err := newClient(c, resty.New())
	if err != nil {
		return nil, err
	}
	client.pushClient, err = newPushClient(c)
	return client, err
}

// newPushClient makes one attempt per report, each on a new connection. The
// panel may close an idle connection just as a report goes out on it. That
// looks the same as a report whose answer got lost, which is never sent again.
func newPushClient(c *conf.NodeConfig) (*resty.Client, error) {
	client := configureClient(c, resty.New()).SetRetryCount(0)
	transport, err := client.Transport()
	if err != nil {
		return nil, err
	}
	transport.DisableKeepAlives = true
	return client, nil
}

// Startup errors go to stderr even with logging off. The request URL
// contains the panel token, so report just the operation and cause.
func panelRequestError(err error) error {
	var requestErr *url.Error
	if errors.As(err, &requestErr) {
		return fmt.Errorf("%s panel: %w", requestErr.Op, requestErr.Err)
	}
	return err
}

func newClient(c *conf.NodeConfig, client *resty.Client) (*Client, error) {
	return &Client{
		client:   configureClient(c, client),
		Token:    c.Key,
		APIHost:  c.APIHost,
		NodeId:   c.NodeID,
		UserList: &UserListBody{},
		AliveMap: &AliveMap{},
	}, nil
}

func configureClient(c *conf.NodeConfig, client *resty.Client) *resty.Client {
	retryCount := conf.DefaultNodeRetryCount
	if c.RetryCount != nil {
		retryCount = *c.RetryCount
	}
	client.SetLogger(logrus.StandardLogger())
	client.SetRetryCount(retryCount)
	client.SetHeader("User-Agent", fmt.Sprintf("v2node go-resty/%s (https://github.com/go-resty/resty)", resty.Version))
	if c.Timeout > 0 {
		client.SetTimeout(time.Duration(c.Timeout) * time.Second)
	} else {
		client.SetTimeout(time.Duration(conf.DefaultNodeTimeout) * time.Second)
	}
	client.OnError(func(req *resty.Request, err error) {
		var v *resty.ResponseError
		if errors.As(err, &v) {
			// v.Response contains the last response from the server
			// v.Err contains the original error
			logrus.Error(v.Err)
		}
	})
	client.SetBaseURL(c.APIHost)
	// set params
	client.SetQueryParams(map[string]string{
		"node_type": "v2node",
		"node_id":   strconv.Itoa(c.NodeID),
		"token":     c.Key,
	})
	return client
}
