package node

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wyx2685/v2node/common/format"
	"github.com/wyx2685/v2node/conf"
	"github.com/wyx2685/v2node/core"
	"github.com/wyx2685/v2node/limiter"
)

func TestLastUserSync(t *testing.T) {
	const uuid = "2eef8601-31b4-4001-b3d4-7432fb74f942"
	const full = `{"users":[{"id":7,"uuid":"` + uuid + `"}]}`
	const empty = `{"users":[]}`
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	ln.Close()
	type reply struct {
		status               int
		body, wantETag, etag string
		allowed              bool
	}
	steps := []reply{
		{200, empty, "", "initial", false},
		{304, "", "initial", "", false},
		{200, full, "initial", "active", true},
		{304, "", "active", "", true},
		{503, empty, "active", "error", true},
		{200, `{"users":null}`, "active", "null", true},
		{200, `{"users":[{}]}`, "active", "invalid", true},
		{200, empty, "active", "expired", false},
		{304, "", "expired", "", false},
		{200, empty, "expired", "still-empty", false},
		{200, full, "still-empty", "renewed", true},
	}
	replies := make(chan reply, len(steps))
	for _, step := range steps {
		replies <- step
	}
	close(replies)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasSuffix(r.URL.Path, "/config"):
			fmt.Fprintf(w, `{"protocol":"vless","network":"tcp","listen_ip":"127.0.0.1","server_port":%d,"base_config":{"push_interval":3600,"pull_interval":3600}}`, port)
		case strings.HasSuffix(r.URL.Path, "/user"):
			step, ok := <-replies
			if !ok {
				t.Error("unexpected additional user fetch")
				w.WriteHeader(500)
				return
			}
			if got := r.Header.Get("If-None-Match"); got != step.wantETag {
				t.Errorf("If-None-Match = %q, want %q", got, step.wantETag)
			}
			w.Header().Set("ETag", step.etag)
			w.WriteHeader(step.status)
			fmt.Fprint(w, step.body)
		case strings.HasSuffix(r.URL.Path, "/alivelist"):
			fmt.Fprint(w, `{"alive":{}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	limiter.Init()
	cfg := conf.New()
	cfg.NodeConfigs = []conf.NodeConfig{{NodeID: 1, APIHost: srv.URL}}
	nodes, err := New(cfg.NodeConfigs)
	if err != nil {
		t.Fatal(err)
	}
	server := core.New(cfg)
	if err := server.Start(nodes.NodeInfos); err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	defer nodes.Close()
	if err := nodes.Start(cfg.NodeConfigs, server); err != nil {
		t.Fatal(err)
	}
	c := nodes.controllers[0]
	manager, err := server.GetUserManager(c.tag)
	if err != nil {
		t.Fatal(err)
	}
	email := format.UserTag(c.tag, uuid)
	ctx := context.Background()
	for i, step := range steps {
		if i > 0 {
			if err := c.nodeInfoMonitor(ctx); err != nil {
				t.Fatal(err)
			}
		}
		_, blocked := c.limiter.CheckLimit(email, "127.0.0.1", true)
		if (manager.GetUser(ctx, email) != nil) != step.allowed || blocked == step.allowed || (len(c.userList) != 0) != step.allowed {
			t.Fatalf("step %d: expected allowed=%v in Xray, limiter and controller", i, step.allowed)
		}
	}
}
