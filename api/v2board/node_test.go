package panel

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/wyx2685/v2node/conf"
)

func TestGetNodeInfoCachesOnlyValidResponses(t *testing.T) {
	const valid = `{"protocol":"vless","base_config":{"push_interval":"30","pull_interval":60}}`
	for _, bad := range []struct {
		status int
		body   string
	}{
		{500, valid}, {304, ""}, {200, "{"}, {200, `{"protocol":"vless"}`},
		{200, `{"protocol":"vless","base_config":{"pull_interval":30}}`},
		{200, `{"protocol":"vless","base_config":{"push_interval":30,"pull_interval":false}}`},
		{200, `{"protocol":"vless","base_config":{"push_interval":0,"pull_interval":60}}`},
	} {
		t.Run(http.StatusText(bad.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("ETag", "invalid")
				w.WriteHeader(bad.status)
				_, _ = w.Write([]byte(bad.body))
			}))
			defer srv.Close()
			client, _ := New(&conf.NodeConfig{APIHost: srv.URL})
			for range 2 {
				if _, err := client.GetNodeInfo(context.Background()); err == nil || client.nodeEtag != "" || client.responseBodyHash != "" {
					t.Fatalf("bad response accepted or cached: %v", err)
				}
			}
		})
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("If-None-Match") == "ok" {
			w.WriteHeader(304)
			return
		}
		w.Header().Set("ETag", "ok")
		_, _ = w.Write([]byte(valid))
	}))
	defer srv.Close()
	client, _ := New(&conf.NodeConfig{APIHost: srv.URL})
	n, err := client.GetNodeInfo(context.Background())
	if err != nil || n == nil || n.PushInterval != 30*time.Second || n.PullInterval != time.Minute {
		t.Fatalf("node=%v err=%v", n, err)
	}
	if n, err := client.GetNodeInfo(context.Background()); n != nil || err != nil {
		t.Fatalf("304: node=%v err=%v", n, err)
	}
}
