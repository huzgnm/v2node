package limiter

import (
	"sync"
	"testing"
	"time"

	panel "github.com/wyx2685/v2node/api/v2board"
	"github.com/wyx2685/v2node/common/format"
)

func testLimiter(t testing.TB, users ...panel.UserInfo) *Limiter {
	t.Helper()
	Init()
	return AddLimiter("vless", "test", users, nil)
}

func TestExpiredDynamicLimitKeepsUser(t *testing.T) {
	l := testLimiter(t, panel.UserInfo{Id: 1, Uuid: "a"})
	if err := l.UpdateDynamicSpeedLimit("test", "a", 1, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if b, rejected := l.CheckLimit(format.UserTag("test", "a"), "192.0.2.1", true); rejected || b != nil {
			t.Fatal("expected normal unlimited access after expiry")
		}
	}
}

func TestConcurrentReportsAndChanges(t *testing.T) {
	u := panel.UserInfo{Id: 1, Uuid: "a", SpeedLimit: 2}
	l := testLimiter(t, u)
	user := format.UserTag("test", "a")
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			for range 500 {
				if b, rejected := l.CheckLimit(user, "192.0.2.1", true); rejected || b == nil {
					t.Error("unexpected limit")
					return
				}
			}
		})
	}
	wg.Go(func() {
		for range 100 {
			l.GetOnlineDevice()
		}
	})
	wg.Go(func() {
		for i := range 100 {
			l.UpdateAliveList(map[int]int{1: i % 2})
			u.SpeedLimit = 1 + i%2
			l.UpdateUser("test", nil, nil, []panel.UserInfo{u})
		}
	})
	wg.Wait()
}

func BenchmarkCheckLimitRepeat(b *testing.B) {
	l := testLimiter(b, panel.UserInfo{Id: 1, Uuid: "a", DeviceLimit: 2, SpeedLimit: 10})
	user := format.UserTag("test", "a")
	l.CheckLimit(user, "192.0.2.1", true)
	b.ReportAllocs()
	for b.Loop() {
		l.CheckLimit(user, "192.0.2.1", true)
	}
}

func TestDeviceReportingAcrossIntervals(t *testing.T) {
	l := testLimiter(t, panel.UserInfo{Id: 1, Uuid: "a", DeviceLimit: 1}, panel.UserInfo{Id: 2, Uuid: "b", DeviceLimit: 1})
	check := func(uuid, ip string, wantReject bool) {
		t.Helper()
		if _, reject := l.CheckLimit(format.UserTag("test", uuid), ip, true); reject != wantReject {
			t.Fatalf("user %s ip %s rejected=%t", uuid, ip, reject)
		}
	}
	check("a", "192.0.2.1", false)
	check("a", "::ffff:192.0.2.1", false)
	online, _ := l.GetOnlineDevice()
	if len(*online) != 1 || (*online)[0] != (panel.OnlineUser{UID: 1, IP: "192.0.2.1"}) {
		t.Fatalf("unexpected devices %v", *online)
	}
	l.UpdateAliveList(map[int]int{1: 1, 2: 1})
	check("b", "192.0.2.1", true)
	check("a", "192.0.2.1", false)
	check("a", "192.0.2.2", true)
	online, _ = l.GetOnlineDevice()
	if len(*online) != 1 || (*online)[0].UID != 1 {
		t.Fatalf("rejected device included: %v", *online)
	}
	l.GetOnlineDevice()
	check("a", "192.0.2.1", true)
}

func TestSharedBucketTracksRateChanges(t *testing.T) {
	u := panel.UserInfo{Id: 1, Uuid: "a", SpeedLimit: 8}
	l := testLimiter(t, u)
	user := format.UserTag("test", "a")
	b, reject := l.CheckLimit(user, "192.0.2.1", true)
	if reject || b == nil || b.Get().Rate() != 1000000 {
		t.Fatal("missing initial rate")
	}
	if err := l.UpdateDynamicSpeedLimit("test", "a", 2, time.Now().Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if next, _ := l.CheckLimit(user, "192.0.2.2", true); next != b || b.Get().Rate() != 250000 {
		t.Fatal("connections should share the temporary limit")
	}
	u.SpeedLimit = 4
	l.UpdateUser("test", nil, nil, []panel.UserInfo{u})
	if b.Get().Rate() != 250000 {
		t.Fatal("lost temporary limit during update")
	}
	if err := l.UpdateDynamicSpeedLimit("test", "a", 2, time.Now().Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	if b.Get().Rate() != 500000 {
		t.Fatal("base rate not restored")
	}
	u.SpeedLimit = 0
	l.UpdateUser("test", nil, nil, []panel.UserInfo{u})
	if next, reject := l.CheckLimit(user, "192.0.2.1", true); reject || next != nil || b.Get() != nil {
		t.Fatal("limit should be removed for existing and new writers")
	}
	l.UpdateUser("test", nil, []panel.UserInfo{u}, nil)
	if _, reject := l.CheckLimit(user, "192.0.2.1", true); !reject {
		t.Fatal("removed user still active")
	}
}

func BenchmarkCheckLimitParallel(b *testing.B) {
	l := testLimiter(b, panel.UserInfo{Id: 1, Uuid: "a", SpeedLimit: 10})
	user := format.UserTag("test", "a")
	b.ReportAllocs()
	b.RunParallel(func(pb *testing.PB) {
		for pb.Next() {
			l.CheckLimit(user, "192.0.2.1", false)
		}
	})
}
