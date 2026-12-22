package panel

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/wyx2685/v2node/conf"
)

func TestReportUserTrafficTellsRejectedFromUnknown(t *testing.T) {
	batch := []UserTraffic{{UID: 1, Upload: 10, Download: 20}}
	for _, tc := range []struct {
		name      string
		status    int
		ok, maybe bool
	}{
		{"accepted", 200, true, false},
		{"panel error", 500, false, false},
		{"panel down behind proxy", 502, false, false},
		{"maintenance", 503, false, false},
		{"proxy timeout", 504, false, true},
		{"cloudflare timeout", 524, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer srv.Close()
			c, err := New(&conf.NodeConfig{APIHost: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			err = c.ReportUserTraffic(context.Background(), batch)
			if (err == nil) != tc.ok || errors.Is(err, ErrTrafficMaybeAccepted) != tc.maybe {
				t.Fatalf("http %d: got %v", tc.status, err)
			}
		})
	}
}

// With the default retry count the panel used to receive, and bill, a slow
// report twice.
func TestSlowTrafficReportIsSentOnce(t *testing.T) {
	var posts atomic.Int32
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		_, _ = io.Copy(io.Discard, r.Body)
		posts.Add(1)
		<-release
	}))
	defer srv.Close()
	defer close(release)
	c, err := New(&conf.NodeConfig{APIHost: srv.URL, Key: "secret-token"})
	if err != nil {
		t.Fatal(err)
	}
	c.pushClient.SetTimeout(200 * time.Millisecond)
	err = c.ReportUserTraffic(context.Background(), []UserTraffic{{UID: 1, Upload: 10}})
	if !errors.Is(err, ErrTrafficMaybeAccepted) || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("got %v", err)
	}
	time.Sleep(300 * time.Millisecond)
	if n := posts.Load(); n != 1 {
		t.Fatalf("panel received the report %d times", n)
	}
	if c.client.RetryCount != conf.DefaultNodeRetryCount {
		t.Fatal("other requests must keep their retries")
	}
}

func TestUnsentTrafficReportCanBeRepeated(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	host := "http://" + ln.Addr().String()
	ln.Close()
	c, err := New(&conf.NodeConfig{APIHost: host})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ReportUserTraffic(context.Background(), []UserTraffic{{UID: 1, Upload: 10}}); err == nil || errors.Is(err, ErrTrafficMaybeAccepted) {
		t.Fatalf("got %v", err)
	}
}

func TestUserListKeepsFirstOfDuplicateUUIDs(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, `{"users":[{"id":1,"uuid":"a"},{"id":2,"uuid":"a"},{"id":3,"uuid":"b"}]}`)
	}))
	defer srv.Close()
	c, err := New(&conf.NodeConfig{APIHost: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	users, err := c.GetUserList(context.Background())
	if err != nil || !slices.Equal(users, []UserInfo{{Id: 1, Uuid: "a"}, {Id: 3, Uuid: "b"}}) {
		t.Fatalf("users=%v err=%v", users, err)
	}
}
