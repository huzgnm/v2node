package dispatcher

import (
	"sync"
	"testing"
)

func TestConcurrentFirstConnectionsShareCounter(t *testing.T) {
	d := new(DefaultDispatcher)
	var wg sync.WaitGroup
	start := make(chan struct{})
	const connections = 64
	for range connections {
		wg.Go(func() {
			<-start
			d.trafficCounter("test").Tx("user", 1)
		})
	}
	close(start)
	wg.Wait()
	if got := d.trafficCounter("test").GetUpCount("user"); got != connections {
		t.Fatalf("got %d bytes for %d connections", got, connections)
	}
}
