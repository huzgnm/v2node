package cmd

import (
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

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
	err := cmd.Run()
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
	for _, doc := range []string{"{", `{"Nodes":[]}`, fmt.Sprintf(`{"Nodes":[{"NodeID":1,"ApiHost":%q,"RetryCount":0}]}`, srv.URL)} {
		if err := os.WriteFile(path, []byte(doc), 0600); err != nil {
			t.Fatal(err)
		}
		nodes, server := currentNodes, currentCore
		if err := reload(path, &nodes, &server); err == nil || nodes != currentNodes || server != currentCore || server.Config == nil {
			t.Fatalf("reload error=%v, expected original nodes and core", err)
		}
	}
}
