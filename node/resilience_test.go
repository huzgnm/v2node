package node

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	panel "github.com/wyx2685/v2node/api/v2board"
	"github.com/wyx2685/v2node/common/format"
	"github.com/wyx2685/v2node/conf"
	"github.com/wyx2685/v2node/core"
	"github.com/wyx2685/v2node/limiter"
)

const (
	uuidA = "11111111-1111-4111-8111-111111111111"
	uuidB = "22222222-2222-4222-8222-222222222222"
	uuidC = "33333333-3333-4333-8333-333333333333"
	// Longer than 30 characters, so the core does not derive a UUID from it.
	uuidBad = "zzzzzzzz-zzzz-zzzz-zzzz-zzzzzzzzzzzz"
)

// fakePanel serves nodes 1, 2, ... on ports[0], ports[1], ...
type fakePanel struct {
	*httptest.Server
	mu         sync.Mutex
	ports      []int
	users      string
	extra      string // more fields for the node config
	pushStatus int
	pushes     []map[int][2]int64
}

func newFakePanel(t *testing.T, users string, ports ...int) *fakePanel {
	p := &fakePanel{ports: ports, users: users, pushStatus: 200}
	p.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		defer p.mu.Unlock()
		switch {
		case strings.HasSuffix(r.URL.Path, "/config"):
			var id int
			fmt.Sscan(r.URL.Query().Get("node_id"), &id)
			fmt.Fprintf(w, `{"protocol":"vless","network":"tcp","listen_ip":"127.0.0.1","server_port":%d,%s"base_config":{"push_interval":3600,"pull_interval":3600}}`, p.ports[id-1], p.extra)
		case strings.HasSuffix(r.URL.Path, "/user"):
			fmt.Fprint(w, p.users)
		case strings.HasSuffix(r.URL.Path, "/push"):
			var got map[int][2]int64
			if err := json.NewDecoder(r.Body).Decode(&got); err != nil {
				t.Error(err)
			}
			p.pushes = append(p.pushes, got)
			w.WriteHeader(p.pushStatus)
		default:
			fmt.Fprint(w, `{"alive":{}}`)
		}
	}))
	t.Cleanup(p.Close)
	return p
}

func (p *fakePanel) set(f func()) {
	p.mu.Lock()
	defer p.mu.Unlock()
	f()
}

func (p *fakePanel) taken() []map[int][2]int64 {
	p.mu.Lock()
	defer p.mu.Unlock()
	pushes := p.pushes
	p.pushes = nil
	return pushes
}

func (p *fakePanel) nodes(ids ...int) []conf.NodeConfig {
	var cfg []conf.NodeConfig
	for _, id := range ids {
		cfg = append(cfg, conf.NodeConfig{NodeID: id, APIHost: p.URL})
	}
	return cfg
}

func userList(uuids ...string) string {
	body := panel.UserListBody{Users: []panel.UserInfo{}}
	for _, uuid := range uuids {
		id := slices.Index([]string{uuidA, uuidB, uuidC}, uuid) + 1
		if id == 0 {
			id = 9
		}
		body.Users = append(body.Users, panel.UserInfo{Id: id, Uuid: uuid})
	}
	data, _ := json.Marshal(body)
	return string(data)
}

func freePort(t *testing.T) int {
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	return ln.Addr().(*net.TCPAddr).Port
}

func startNodes(t *testing.T, cfg []conf.NodeConfig) (*Node, *core.V2Core, error) {
	limiter.Init()
	nodes, err := New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	server := core.New(conf.New())
	server.ReloadCh = make(chan struct{}, 1)
	if err := server.Start(nodes.NodeInfos); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nodes.Close(); server.Close() })
	return nodes, server, nodes.Start(cfg, server)
}

func listening(port int) bool {
	c, err := net.DialTimeout("tcp4", fmt.Sprintf("127.0.0.1:%d", port), time.Second)
	if err != nil {
		return false
	}
	c.Close()
	return true
}

func TestUserSyncSurvivesBadRecords(t *testing.T) {
	for _, tc := range []struct {
		name  string
		lists [][]string // what the panel sends
		want  [][]string // who may connect afterwards
	}{
		{"malformed UUID appears", [][]string{{uuidA, uuidB}, {uuidA, uuidBad, uuidC}, {uuidA, uuidC}, {uuidA}}, [][]string{{uuidA, uuidB}, {uuidA, uuidC}, {uuidA, uuidC}, {uuidA}}},
		{"malformed UUID at start", [][]string{{uuidBad, uuidA}, {uuidBad, uuidB}, {uuidB}}, [][]string{{uuidA}, {uuidB}, {uuidB}}},
		{"only a malformed UUID", [][]string{{uuidBad}, {uuidBad, uuidA}, {}}, [][]string{{}, {uuidA}, {}}},
		{"duplicate UUID", [][]string{{uuidA, uuidB}, {uuidA, uuidA}, {uuidA, uuidC}, {uuidC}}, [][]string{{uuidA, uuidB}, {uuidA}, {uuidA, uuidC}, {uuidC}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newFakePanel(t, userList(tc.lists[0]...), freePort(t))
			nodes, server, err := startNodes(t, p.nodes(1))
			if err != nil {
				t.Fatal(err)
			}
			c := nodes.controllers[0]
			manager, err := server.GetUserManager(c.tag)
			if err != nil {
				t.Fatal(err)
			}
			for i, list := range tc.lists {
				if i > 0 {
					p.set(func() { p.users = userList(list...) })
					if err := c.nodeInfoMonitor(context.Background()); err != nil {
						t.Fatal(err)
					}
				}
				if len(c.userList) != len(tc.want[i]) {
					t.Fatalf("step %d: recorded users %v", i, c.userList)
				}
				for _, uuid := range []string{uuidA, uuidB, uuidC, uuidBad} {
					email := format.UserTag(c.tag, uuid)
					want := slices.Contains(tc.want[i], uuid)
					_, blocked := c.limiter.CheckLimit(email, "127.0.0.1", true)
					if inCore := manager.GetUser(context.Background(), email) != nil; inCore != want || blocked == want {
						t.Fatalf("step %d: user %.4s in core=%v blocked=%v, want access=%v", i, uuid, inCore, blocked, want)
					}
				}
			}
		})
	}
}

func TestShortUUIDDoesNotCrashShadowsocks2022(t *testing.T) {
	p := newFakePanel(t, userList("short", uuidA), freePort(t))
	p.Config.Handler = func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasSuffix(r.URL.Path, "/config") {
				fmt.Fprintf(w, `{"protocol":"shadowsocks","network":"tcp","listen_ip":"127.0.0.1","server_port":%d,"cipher":"2022-blake3-aes-128-gcm","server_key":"MTIzNDU2Nzg5MDEyMzQ1Ng==","base_config":{"push_interval":3600,"pull_interval":3600}}`, p.ports[0])
				return
			}
			next.ServeHTTP(w, r)
		})
	}(p.Config.Handler)
	nodes, _, err := startNodes(t, p.nodes(1))
	if err != nil {
		t.Fatal(err)
	}
	if users := nodes.controllers[0].userList; len(users) != 1 || users[0].Uuid != uuidA {
		t.Fatalf("users = %v", users)
	}
}

func TestBusyPortOnlyStopsItsOwnNode(t *testing.T) {
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	good, bad := freePort(t), busy.Addr().(*net.TCPAddr).Port
	p := newFakePanel(t, userList(uuidA), good, bad)
	nodes, server, err := startNodes(t, p.nodes(2, 1))
	if err != nil {
		t.Fatalf("one busy port stopped every node: %v", err)
	}
	if !listening(good) || !nodes.HasFailed() {
		t.Fatal("expected node 1 up and node 2 waiting")
	}
	if nodes.RetryFailed(context.Background(), server) || !nodes.HasFailed() {
		t.Fatal("the port is still busy")
	}
	busy.Close()
	if nodes.RetryFailed(context.Background(), server) || nodes.HasFailed() || !listening(bad) || !listening(good) {
		t.Fatal("node 2 should have come up")
	}
	manager, err := server.GetUserManager(nodes.controllers[0].tag)
	if err != nil || manager.GetUser(context.Background(), format.UserTag(nodes.controllers[0].tag, uuidA)) == nil {
		t.Fatalf("node 2 has no users: %v", err)
	}
}

func TestPanelChangeToFailedNodeAsksForReload(t *testing.T) {
	var busy [2]net.Listener
	for i := range busy {
		ln, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		busy[i] = ln
	}
	first, second := busy[0].Addr().(*net.TCPAddr).Port, busy[1].Addr().(*net.TCPAddr).Port
	p := newFakePanel(t, userList(uuidA), freePort(t), first, second)
	nodes, server, err := startNodes(t, p.nodes(1, 2, 3))
	if err != nil {
		t.Fatal(err)
	}
	// Node 2 comes up in the same pass that finds the change to node 3.
	busy[0].Close()
	p.set(func() { p.ports[2] = freePort(t) })
	if !nodes.RetryFailed(context.Background(), server) {
		t.Fatal("missed the panel change")
	}
	if len(nodes.failed) != 1 || nodes.failed[0].conf.NodeID != 3 {
		t.Fatal("a running node must not be started again")
	}
}

func TestStartFailsWhenNoNodeComesUp(t *testing.T) {
	busy, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	p := newFakePanel(t, userList(uuidA), busy.Addr().(*net.TCPAddr).Port)
	if _, _, err := startNodes(t, p.nodes(1)); err == nil {
		t.Fatal("expected an error")
	}
}

func TestDuplicateNodeKeepsTheFirst(t *testing.T) {
	port := freePort(t)
	p := newFakePanel(t, userList(uuidA), port)
	nodes, _, err := startNodes(t, p.nodes(1, 1))
	if err != nil {
		t.Fatal(err)
	}
	if !listening(port) || nodes.HasFailed() {
		t.Fatal("expected the first node to run and no retry")
	}
	if _, err := limiter.GetLimiter(nodes.controllers[0].tag); err != nil {
		t.Fatal("the duplicate removed the limiter of the running node")
	}
}

func TestRejectedTrafficIsReportedLaterOnce(t *testing.T) {
	p := newFakePanel(t, userList(uuidA), freePort(t))
	nodes, _, err := startNodes(t, p.nodes(1))
	if err != nil {
		t.Fatal(err)
	}
	c := nodes.controllers[0]
	report := func(status int, traffic ...panel.UserTraffic) []map[int][2]int64 {
		t.Helper()
		p.set(func() { p.pushStatus = status })
		c.backlog.add(traffic)
		if err := c.reportUserTrafficTask(context.Background()); err != nil {
			t.Fatal(err)
		}
		return p.taken()
	}
	report(500, panel.UserTraffic{UID: 1, Upload: 10, Download: 20})
	report(503, panel.UserTraffic{UID: 1, Upload: 1, Download: 2}, panel.UserTraffic{UID: 2, Upload: 5})
	if got := report(200); len(got) != 1 || got[0][1] != [2]int64{11, 22} || got[0][2] != [2]int64{5, 0} {
		t.Fatalf("after the panel recovered: %v", got)
	}
	if got := report(200); len(got) != 0 {
		t.Fatalf("reported again: %v", got)
	}
	// The panel may have billed this one, so it must not come back.
	report(504, panel.UserTraffic{UID: 1, Upload: 7})
	if got := report(200); len(got) != 0 {
		t.Fatalf("report with unknown outcome repeated: %v", got)
	}
}

// Send real traffic through a node and account for every byte across a reload
// and a shutdown.
func TestReloadAndShutdownKeepTraffic(t *testing.T) {
	echo, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer echo.Close()
	go func() {
		for {
			c, err := echo.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); _, _ = io.Copy(c, c) }()
		}
	}()
	port := freePort(t)
	p := newFakePanel(t, userList(uuidA), port, freePort(t))
	// The default outbound refuses loopback targets.
	p.extra = `"routes":[{"id":1,"match":[],"action":"default_out","action_value":"{\"tag\":\"test_out\",\"protocol\":\"freedom\",\"settings\":{\"firewall\":[{\"action\":\"allow\"}]}}"}],`

	const size = 100000
	transfer := func() {
		t.Helper()
		c, err := net.Dial("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(5 * time.Second))
		id, _ := hex.DecodeString(strings.ReplaceAll(uuidA, "-", ""))
		target := echo.Addr().(*net.TCPAddr).Port
		request := append(append([]byte{0}, id...), 0, 1, byte(target>>8), byte(target), 1, 127, 0, 0, 1)
		go c.Write(append(request, bytes.Repeat([]byte{'x'}, size)...))
		if _, err := io.ReadFull(c, make([]byte, 2+size)); err != nil {
			t.Fatalf("proxied transfer: %v", err)
		}
	}

	cfg := p.nodes(1, 2)
	first, firstCore, err := startNodes(t, cfg)
	if err != nil {
		t.Fatal(err)
	}
	transfer()
	if err := errors.Join(first.Close(), firstCore.Close()); err != nil {
		t.Fatal(err)
	}
	// The panel being down must not matter during the reload.
	p.set(func() { p.pushStatus = 500 })
	second, secondCore, err := startNodes(t, cfg)
	if err != nil {
		t.Fatal(err)
	}
	second.AdoptTraffic(first)
	first.FlushTraffic(time.Second)
	if got := p.taken(); len(got) != 0 {
		t.Fatalf("traffic left the process during the reload: %v", got)
	}
	transfer()
	if err := errors.Join(second.Close(), secondCore.Close()); err != nil {
		t.Fatal(err)
	}
	p.set(func() { p.pushStatus = 200 })
	second.FlushTraffic(5 * time.Second)
	got := p.taken()
	if len(got) != 1 || got[0][1] != [2]int64{2 * size, 2 * size} {
		t.Fatalf("reported %v, want %d each way for user 1", got, 2*size)
	}
}
