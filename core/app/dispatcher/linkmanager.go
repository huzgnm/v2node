package dispatcher

import (
	"sync"

	"github.com/xtls/xray-core/common"
	"github.com/xtls/xray-core/common/buf"
	"github.com/xtls/xray-core/common/protocol"
	"github.com/xtls/xray-core/proxy/anytls"
	"github.com/xtls/xray-core/proxy/tuic"
)

type ManagedWriter struct {
	writer buf.Writer
	link   *trackedLink
}

func (w *ManagedWriter) WriteMultiBuffer(mb buf.MultiBuffer) error {
	return w.writer.WriteMultiBuffer(mb)
}

func (w *ManagedWriter) Close() error {
	w.link.remove()
	return common.Close(w.writer)
}

type trackedLink struct {
	manager *LinkManager
	stop    func()
}

type LinkManager struct {
	user   *protocol.MemoryUser
	links  map[*trackedLink]struct{}
	mu     sync.RWMutex
	closed bool
}

// TUIC and AnyTLS do not attach an account cancellation context to streams.
func needsLinkTracking(user *protocol.MemoryUser) bool {
	switch user.Account.(type) {
	case *tuic.MemoryAccount, *anytls.MemoryAccount:
		return true
	default:
		return false
	}
}

func (d *DefaultDispatcher) RegisterUser(user *protocol.MemoryUser) {
	if !needsLinkTracking(user) {
		return
	}
	manager := &LinkManager{user: user}
	if old, ok := d.linkManagers.Swap(user.Email, manager); ok {
		old.(*LinkManager).CloseAll()
	}
}

func (d *DefaultDispatcher) UnregisterUser(email string) {
	if old, ok := d.linkManagers.LoadAndDelete(email); ok {
		old.(*LinkManager).CloseAll()
	}
}

func (d *DefaultDispatcher) trackLink(user *protocol.MemoryUser, writer buf.Writer, reader buf.Reader) (buf.Writer, bool) {
	if !needsLinkTracking(user) {
		return writer, true
	}
	link := d.track(user, func() {
		common.Close(writer)
		common.Interrupt(reader)
	})
	if link == nil {
		return writer, false
	}
	return &ManagedWriter{writer: writer, link: link}, true
}

func (d *DefaultDispatcher) track(user *protocol.MemoryUser, stop func()) *trackedLink {
	value, ok := d.linkManagers.Load(user.Email)
	if !ok {
		return nil
	}
	manager := value.(*LinkManager)
	manager.mu.Lock()
	defer manager.mu.Unlock()
	if manager.closed || manager.user != user {
		return nil
	}
	if manager.links == nil {
		manager.links = make(map[*trackedLink]struct{})
	}
	link := &trackedLink{manager: manager, stop: stop}
	manager.links[link] = struct{}{}
	return link
}

func (link *trackedLink) remove() {
	m := link.manager
	m.mu.Lock()
	delete(m.links, link)
	m.mu.Unlock()
}

func (m *LinkManager) CloseAll() {
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		return
	}
	m.closed = true

	links := m.links
	m.links = nil
	m.mu.Unlock()

	for link := range links {
		link.stop()
	}
}
