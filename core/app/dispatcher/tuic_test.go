package dispatcher

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"

	panel "github.com/wyx2685/v2node/api/v2board"
	"github.com/wyx2685/v2node/common/format"
	"github.com/wyx2685/v2node/limiter"
	"github.com/xtls/xray-core/common/buf"
	"github.com/xtls/xray-core/common/net"
	"github.com/xtls/xray-core/common/protocol"
	"github.com/xtls/xray-core/common/session"
	"github.com/xtls/xray-core/features/outbound"
	"github.com/xtls/xray-core/proxy/tuic"
	"github.com/xtls/xray-core/transport"
)

type testOutbounds struct {
	outbound.Manager
	handler outbound.Handler
}

func (m testOutbounds) GetDefaultHandler() outbound.Handler { return m.handler }

type waitingOutbound struct {
	outbound.Handler
	started chan context.Context
}

func (h *waitingOutbound) Tag() string { return "test" }
func (h *waitingOutbound) Dispatch(ctx context.Context, _ *transport.Link) {
	h.started <- ctx
	<-ctx.Done()
}

func TestTUICRevocationCancelsOnlyRemovedUsersDispatch(t *testing.T) {
	const tag = "tuic-test"
	limiter.Init()
	limiter.AddLimiter("tuic", tag, []panel.UserInfo{{Id: 1, Uuid: "one"}, {Id: 2, Uuid: "two"}}, nil)
	defer limiter.DeleteLimiter(tag)
	handler := &waitingOutbound{started: make(chan context.Context, 3)}
	d := &DefaultDispatcher{ohm: testOutbounds{handler: handler}}
	parent, cancel := context.WithCancel(context.Background())
	defer cancel()
	start := func(id string, dest net.Destination) (context.Context, <-chan error) {
		user := &protocol.MemoryUser{Email: format.UserTag(tag, id), Account: &tuic.MemoryAccount{}}
		d.RegisterUser(user)
		ctx := session.ContextWithInbound(parent, &session.Inbound{Tag: tag, User: user, Source: net.TCPDestination(net.LocalHostIP, 1234)})
		// As with TUIC, the buffers do not own the underlying stream.
		link := &transport.Link{Reader: buf.NewReader(strings.NewReader("")), Writer: buf.NewWriter(io.Discard)}
		done := make(chan error, 1)
		go func() { done <- d.DispatchLink(ctx, dest, link) }()
		select {
		case running := <-handler.started:
			return running, done
		case err := <-done:
			t.Fatalf("dispatch ended before reaching outbound: %v", err)
		case <-time.After(2 * time.Second):
			t.Fatal("dispatch did not start")
		}
		return nil, nil
	}
	for _, dest := range []net.Destination{net.TCPDestination(net.LocalHostIP, 80), net.UDPDestination(net.LocalHostIP, 53)} {
		_, first := start("one", dest)
		other, second := start("two", dest)
		d.UnregisterUser(format.UserTag(tag, "one"))
		select {
		case err := <-first:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("revoked TUIC dispatch is still active")
		}
		if other.Err() != nil {
			t.Fatal("revocation interrupted a different user")
		}
		d.UnregisterUser(format.UserTag(tag, "two"))
		select {
		case err := <-second:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("second dispatch did not finish")
		}
	}
}

func TestTUICRegistrationReplacesOldStreams(t *testing.T) {
	d := new(DefaultDispatcher)
	old := &protocol.MemoryUser{Email: "same", Account: &tuic.MemoryAccount{}}
	next := &protocol.MemoryUser{Email: old.Email, Account: &tuic.MemoryAccount{}}
	d.RegisterUser(old)
	stopped := 0
	for range 2 {
		if d.track(old, func() { stopped++ }) == nil {
			t.Fatal("could not register stream")
		}
	}
	finished := d.track(old, func() { t.Error("completed stream retained") })
	finished.remove()
	d.RegisterUser(next)
	if stopped != 2 || d.track(old, func() {}) != nil {
		t.Fatal("old account was not fully retired")
	}
	current := d.track(next, func() { stopped++ })
	if current == nil {
		t.Fatal("new account rejected")
	}
	d.UnregisterUser(next.Email)
	current.remove()
	d.UnregisterUser(next.Email)
	if stopped != 3 || d.track(next, func() {}) != nil {
		t.Fatal("removed account accepted or stopped twice")
	}
}
