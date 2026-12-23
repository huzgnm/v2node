package cmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/wyx2685/v2node/conf"
	"github.com/wyx2685/v2node/core"
	"github.com/wyx2685/v2node/limiter"
	"github.com/wyx2685/v2node/node"
)

func TestBadNodeAddReturnsFailure(t *testing.T) {
	if os.Getenv("V2NODE_TEST_CLI") == "1" {
		command.SetArgs([]string{"node", "add"})
		Run()
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestBadNodeAddReturnsFailure$")
	cmd.Env = append(os.Environ(), "V2NODE_TEST_CLI=1")
	out, err := cmd.CombinedOutput()
	if !strings.Contains(string(out), "Error:") || strings.Contains(string(out), "Usage:") {
		t.Fatalf("unexpected CLI error: %s", out)
	}
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("expected exit status 1, got %v", err)
	}
}

func TestReloadKeepsCoreOnPreflightFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "config.json")
	currentNodes := &node.Node{}
	currentCore := core.New(conf.New())
	for _, doc := range []string{"{", `{}`, `{"Nodes":null}`, `{"Nodes":""}`, `{"Nodes":{}}`, fmt.Sprintf(`{"Nodes":[{"NodeID":1,"ApiHost":%q,"RetryCount":0}]}`, srv.URL)} {
		if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
		nodes, server := currentNodes, currentCore
		if err := reload(context.Background(), path, &nodes, &server); err == nil || nodes != currentNodes || server != currentCore || server.Config == nil {
			t.Fatalf("reload error=%v, expected original nodes and core", err)
		}
	}
}

func TestStopServerTimeoutKeepsCoreUntilWorkersReturn(t *testing.T) {
	release, closed := make(chan struct{}), make(chan struct{})
	err := stopServer(func() error { <-release; return nil }, func() error { close(closed); return nil }, 20*time.Millisecond)
	if err == nil {
		t.Fatal("missing timeout")
	}
	select {
	case <-closed:
		t.Fatal("core closed under a running worker")
	default:
	}
	close(release)
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("shutdown did not complete")
	}
}

func TestLogCanBeEnabledAndDisabledOnReload(t *testing.T) {
	prev, level := log.StandardLogger().Out, log.GetLevel()
	t.Cleanup(func() { log.SetOutput(prev); log.SetLevel(level) })
	c := conf.New()
	c.LogConfig.Output = filepath.Join(t.TempDir(), "optional.log")
	configureLog(c)
	log.Error("suppressed")
	if _, err := os.Stat(c.LogConfig.Output); !os.IsNotExist(err) || log.StandardLogger().Out != io.Discard {
		t.Fatal("disabled logger opened a file or console")
	}
	c.LogConfig.Level = "info"
	configureLog(c)
	log.Info("visible")
	c.LogConfig.Level = "none"
	configureLog(c)
	log.Error("suppressed")
	data, err := os.ReadFile(c.LogConfig.Output)
	if err != nil || !strings.Contains(string(data), "visible") || strings.Contains(string(data), "suppressed") {
		t.Fatalf("unexpected output %q, %v", data, err)
	}
}

func TestReloadKeepsAllNodesWhenSecondUserListFails(t *testing.T) {
	const valid = `{"users":[{"id":1,"uuid":"2eef8601-31b4-4001-b3d4-7432fb74f942"}]}`
	for _, tc := range []struct {
		name   string
		status int
		body   string
	}{
		{"error with valid payload", http.StatusServiceUnavailable, valid},
		{"missing user list", http.StatusOK, `{}`},
		{"null user list", http.StatusOK, `{"users":null}`},
		{"truncated empty list", http.StatusOK, `{"users":[]`},
		{"missing user", http.StatusOK, `{"users":[null]}`},
		{"truncated JSON", http.StatusOK, strings.TrimSuffix(valid, "}")},
		{"unexpected not modified", http.StatusNotModified, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			requested := make(chan string, 4)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/api/v2/server/config":
					fmt.Fprint(w, `{"protocol":"vless","base_config":{"push_interval":10,"pull_interval":10}}`)
				case "/api/v1/server/UniProxy/user":
					id := r.URL.Query().Get("node_id")
					requested <- id
					if id == "2" {
						w.WriteHeader(tc.status)
						fmt.Fprint(w, tc.body)
						return
					}
					fmt.Fprint(w, valid)
				case "/api/v1/server/UniProxy/alivelist":
					fmt.Fprint(w, `{"alive":{}}`)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			path := filepath.Join(t.TempDir(), "config.json")
			doc := fmt.Sprintf(`{"Nodes":[{"NodeID":1,"ApiHost":%q,"RetryCount":0},{"NodeID":2,"ApiHost":%q,"RetryCount":0}]}`, srv.URL, srv.URL)
			if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
				t.Fatal(err)
			}
			oldNodes, oldServer := &node.Node{}, core.New(conf.New())
			nodes, server := oldNodes, oldServer
			err := reload(context.Background(), path, &nodes, &server)
			if err == nil || !strings.Contains(err.Error(), "prepare node 2") || nodes != oldNodes || server != oldServer || server.Config == nil {
				t.Fatalf("old server should be intact, error=%v", err)
			}
			if len(requested) != 2 || <-requested != "1" || <-requested != "2" {
				t.Fatal("expected exactly one user fetch per node")
			}
		})
	}
}

func TestCancelReloadWhileFetchingUsers(t *testing.T) {
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/config") {
			fmt.Fprint(w, `{"protocol":"vless","base_config":{"push_interval":10,"pull_interval":10}}`)
			return
		}
		close(started)
		<-r.Context().Done()
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "config.json")
	doc := fmt.Sprintf(`{"Nodes":[{"NodeID":1,"ApiHost":%q,"Timeout":15,"RetryCount":0}]}`, srv.URL)
	if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	oldNodes, oldCore := &node.Node{}, core.New(conf.New())
	nodes, server := oldNodes, oldCore
	done := make(chan error, 1)
	go func() { done <- reload(ctx, path, &nodes, &server) }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("missing user list request")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) || nodes != oldNodes || server != oldCore || server.Config == nil {
			t.Fatalf("expected cancellation before shutdown, got %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reload did not honor cancellation")
	}
}

func TestLegacyDefaultStartupErrorOmitsPanelToken(t *testing.T) {
	if path := os.Getenv("V2NODE_TEST_STARTUP_CONFIG"); path != "" {
		command.SetArgs([]string{"server", "--config", path})
		Run()
		return
	}
	srv := httptest.NewServer(http.NotFoundHandler())
	srv.Close()
	path := filepath.Join(t.TempDir(), "config.json")
	const key = "test-panel-token"
	doc := fmt.Sprintf(`{"Log":{"Level":"warning","Output":"","Access":"none"},"Nodes":[{"NodeID":1,"ApiHost":%q,"ApiKey":%q,"RetryCount":0}]}`, srv.URL, key)
	if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestLegacyDefaultStartupErrorOmitsPanelToken$")
	cmd.Env = append(os.Environ(), "V2NODE_TEST_STARTUP_CONFIG="+path)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	err := cmd.Run()
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 1 {
		t.Fatalf("expected startup failure, got %v", err)
	}
	msg := stderr.String()
	if !strings.Contains(msg, "Error: Get node info failed") || strings.Contains(msg, key) || strings.Contains(msg, "token=") || strings.Count(msg, "\n") != 1 {
		t.Fatalf("expected a single startup error without a token, got %q", msg)
	}
}

func TestReloadRejectsInvalidRemotePairBeforeShutdown(t *testing.T) {
	dir := t.TempDir()
	cert, key := filepath.Join(dir, "node.crt"), filepath.Join(dir, "node.key")
	for _, path := range []string{cert, key} {
		if err := os.WriteFile(path, []byte("unchanged"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		second := r.URL.Query().Get("node_id") == "2"
		if strings.HasSuffix(r.URL.Path, "/config") {
			if second {
				fmt.Fprintf(w, `{"protocol":"vless","tls":1,"tls_settings":{"cert_mode":"remote","cert_file":%q,"key_file":%q,"tls_cert":"invalid","tls_key":"invalid"},"base_config":{"push_interval":10,"pull_interval":10}}`, cert, key)
				return
			}
			fmt.Fprint(w, `{"protocol":"vless","base_config":{"push_interval":10,"pull_interval":10}}`)
			return
		}
		if second {
			t.Error("invalid remote pair should fail before fetching users")
		}
		fmt.Fprint(w, `{"users":[]}`)
	}))
	defer srv.Close()
	path := filepath.Join(dir, "config.json")
	doc := fmt.Sprintf(`{"Nodes":[{"NodeID":1,"ApiHost":%q},{"NodeID":2,"ApiHost":%q}]}`, srv.URL, srv.URL)
	if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	oldNodes, oldCore := &node.Node{}, core.New(conf.New())
	nodes, server := oldNodes, oldCore
	err := reload(context.Background(), path, &nodes, &server)
	if err == nil || !strings.Contains(err.Error(), "prepare node 2: invalid remote certificate") || nodes != oldNodes || server != oldCore || server.Config == nil {
		t.Fatalf("expected TLS failure before shutdown, got %v", err)
	}
	for _, path := range []string{cert, key} {
		if data, err := os.ReadFile(path); err != nil || string(data) != "unchanged" {
			t.Fatalf("preflight disturbed %s: %v", path, err)
		}
	}
}

func TestReloadKeepsOtherNodesWhenOneCannotStart(t *testing.T) {
	var ports [3]int // node 1, node 2, taken by another program
	for i := range ports {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		ports[i] = ln.Addr().(*net.TCPAddr).Port
		if i == 2 {
			defer ln.Close()
		} else {
			ln.Close()
		}
	}
	var broken atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !strings.HasSuffix(r.URL.Path, "/config") {
			fmt.Fprint(w, `{"users":[]}`)
			return
		}
		port, routes := ports[0], "[]"
		if r.URL.Query().Get("node_id") == "2" {
			port = ports[1]
			if broken.Load() {
				port, routes = ports[2], `[{"id":1,"match":["1.2.3.4/99"],"action":"block_ip"}]`
			}
		}
		fmt.Fprintf(w, `{"protocol":"vless","network":"tcp","listen_ip":"127.0.0.1","server_port":%d,"routes":%s,"base_config":{"push_interval":600,"pull_interval":600}}`, port, routes)
	}))
	defer srv.Close()
	path := filepath.Join(t.TempDir(), "config.json")
	doc := fmt.Sprintf(`{"Nodes":[{"NodeID":1,"ApiHost":%q},{"NodeID":2,"ApiHost":%q}]}`, srv.URL, srv.URL)
	if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
		t.Fatal(err)
	}
	limiter.Init()
	nodes, server := &node.Node{}, core.New(conf.New())
	server.ReloadCh = make(chan struct{}, 1)
	if err := server.Start(nil); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if server != nil {
			nodes.Close()
			server.Close()
		}
	}()
	for _, state := range []bool{false, true, false} {
		broken.Store(state)
		// Another node saw the same change while this reload was starting.
		server.ReloadCh <- struct{}{}
		if err := reload(context.Background(), path, &nodes, &server); err != nil {
			t.Fatalf("broken=%v: %v", state, err)
		}
		if len(server.ReloadCh) != 0 {
			t.Fatalf("broken=%v: a second reload would follow", state)
		}
		conn, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", ports[0]), time.Second)
		if err != nil {
			t.Fatalf("broken=%v: node 1 went down: %v", state, err)
		}
		conn.Close()
		if nodes.HasFailed() != state {
			t.Fatalf("broken=%v: HasFailed=%v", state, nodes.HasFailed())
		}
	}
}
