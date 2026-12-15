package node

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wyx2685/v2node/conf"
)

func TestColdStartLimitsPanelConcurrencyAndKeepsOrder(t *testing.T) {
	var active, requests atomic.Int32
	ready := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/user") {
			fmt.Fprint(w, `{"users":[]}`)
			return
		}
		if active.Add(1) > startupConcurrency {
			t.Error("too many simultaneous config requests")
		}
		defer active.Add(-1)
		if requests.Add(1) == startupConcurrency {
			close(ready)
		}
		select {
		case <-ready:
		case <-r.Context().Done():
			return
		case <-time.After(3 * time.Second):
			t.Error("config requests did not overlap")
			w.WriteHeader(503)
			return
		}
		fmt.Fprintf(w, `{"protocol":"vless","server_port":%s,"base_config":{"push_interval":10,"pull_interval":10}}`, r.URL.Query().Get("node_id"))
	}))
	defer srv.Close()
	cfg := make([]conf.NodeConfig, 2*startupConcurrency+1)
	for i := range cfg {
		cfg[i] = conf.NodeConfig{NodeID: 100 - i, APIHost: srv.URL}
	}
	n, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if requests.Load() != int32(len(cfg)) {
		t.Fatalf("config fetch count = %d", requests.Load())
	}
	for i, c := range n.controllers {
		if c.info != n.NodeInfos[i] || c.conf.NodeID != cfg[i].NodeID || c.info.Common.ServerPort != cfg[i].NodeID || c.userList == nil {
			t.Fatalf("incorrect snapshot at index %d", i)
		}
	}
}

func TestColdStartCancelsOtherRequestsOnFailure(t *testing.T) {
	started, canceled := make(chan struct{}), make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("node_id") == "1" {
			close(started)
			select {
			case <-r.Context().Done():
				close(canceled)
			case <-time.After(3 * time.Second):
				t.Error("pending request was not canceled")
			}
			return
		}
		select {
		case <-started:
		case <-time.After(3 * time.Second):
			t.Error("first request did not start")
		}
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	n, err := New([]conf.NodeConfig{{NodeID: 1, APIHost: srv.URL}, {NodeID: 2, APIHost: srv.URL}})
	if n != nil || err == nil || !strings.Contains(err.Error(), "node 2 config: get node config: http 503") {
		t.Fatalf("expected original panel error, got %v", err)
	}
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Error("missing cancellation")
	}
}
