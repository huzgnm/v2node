package cmd

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	log "github.com/sirupsen/logrus"
	"github.com/wyx2685/v2node/conf"
	"github.com/wyx2685/v2node/core"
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
		if err := reload(path, &nodes, &server); err == nil || nodes != currentNodes || server != currentCore || server.Config == nil {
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
