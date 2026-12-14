package node

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	panel "github.com/wyx2685/v2node/api/v2board"
	"github.com/wyx2685/v2node/conf"
)

func TestReloadLetsTrafficPostFinish(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		close(started)
		<-release
		_, _ = w.Write([]byte("{}"))
	}))
	defer srv.Close()
	zero := 0
	client, err := panel.New(&conf.NodeConfig{APIHost: srv.URL, RetryCount: &zero})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- sendTraffic(ctx, client, []panel.UserTraffic{{UID: 1, Upload: 123}}) }()
	select {
	case <-started:
	case <-time.After(time.Second):
		close(release)
		t.Fatal("no POST")
	}
	cancel()
	select {
	case err := <-done:
		close(release)
		t.Fatalf("in-flight POST interrupted: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	close(release)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
