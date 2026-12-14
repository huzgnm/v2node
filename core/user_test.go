package core

import (
	"sync"
	"testing"

	"github.com/wyx2685/v2node/common/counter"
	"github.com/wyx2685/v2node/core/app/dispatcher"
)

func TestTrafficReportsKeepConcurrentWrites(t *testing.T) {
	vc := New(nil)
	vc.dispatcher = &dispatcher.DefaultDispatcher{}
	vc.users.uidMap["user"] = 1
	c := counter.NewTrafficCounter()
	vc.dispatcher.Counter.Store("test", c)
	traffic := c.GetCounter("user")
	traffic.UpCounter.Add(1000)
	if report, err := vc.GetUserTrafficSlice("test", 1); err != nil || len(report) != 0 {
		t.Fatal("expected traffic at the threshold to roll over")
	}

	var up, down int64
	report := func() {
		batch, err := vc.GetUserTrafficSlice("test", 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, item := range batch {
			if item.UID != 1 {
				t.Fatal("wrong user")
			}
			up += item.Upload
			down += item.Download
		}
	}
	const writes = 10000
	var wg sync.WaitGroup
	wg.Go(func() {
		for range writes {
			traffic.UpCounter.Add(1)
			traffic.DownCounter.Add(2)
		}
	})
	for range 200 {
		report()
	}
	wg.Wait()
	report()
	if up != 1000+writes || down != 2*writes {
		t.Fatalf("incorrect traffic totals: up=%d down=%d", up, down)
	}
}
