package panel

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/vmihailenco/msgpack/v5"
	"github.com/wyx2685/v2node/conf"
)

func TestUserListFormatsAndETag(t *testing.T) {
	want := UserInfo{Id: 7, Uuid: "example", SpeedLimit: 42, DeviceLimit: 2}
	msg, err := msgpack.Marshal(UserListBody{Users: []UserInfo{want}})
	if err != nil {
		t.Fatal(err)
	}
	for mime, body := range map[string][]byte{
		"application/json":      []byte(`{"meta":"users","users":[{"id":7,"uuid":"example","speed_limit":42,"device_limit":2}],"extra":true}`),
		"application/x-msgpack": msg,
	} {
		t.Run(mime, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("If-None-Match") == "accepted" {
					w.WriteHeader(http.StatusNotModified)
					return
				}
				w.Header().Set("Content-Type", mime)
				w.Header().Set("ETag", "accepted")
				_, _ = w.Write(body)
			}))
			defer srv.Close()
			c, err := New(&conf.NodeConfig{APIHost: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			users, err := c.GetUserList(context.Background())
			if err != nil || len(users) != 1 || users[0] != want {
				t.Fatalf("users=%v err=%v", users, err)
			}
			users, err = c.GetUserList(context.Background())
			if users != nil || err != nil {
				t.Fatalf("cached users=%v err=%v", users, err)
			}
		})
	}
}

func TestUserListSkipsBadRecordsAndCachesOnlyUsableLists(t *testing.T) {
	first := UserInfo{Id: 1, Uuid: "first", SpeedLimit: 42}
	last := UserInfo{Id: 2, Uuid: "last", DeviceLimit: 3}
	bad := []UserInfo{{Id: -1, Uuid: "negative"}, {Uuid: "zero"}, {Id: 3}, {Id: 4, Uuid: "  "}}
	mixed := append([]UserInfo{first}, bad...)
	mixed = append(mixed, last)
	for _, mime := range []string{"application/json", "application/x-msgpack"} {
		t.Run(mime, func(t *testing.T) {
			encode := func(body UserListBody) []byte {
				marshal := json.Marshal
				if mime == "application/x-msgpack" {
					marshal = msgpack.Marshal
				}
				data, err := marshal(body)
				if err != nil {
					t.Fatal(err)
				}
				return data
			}
			responses := make(chan []byte, 5)
			for _, list := range [][]UserInfo{nil, bad, mixed, {}} {
				responses <- encode(UserListBody{Users: list})
			}
			responses <- append(encode(UserListBody{Users: []UserInfo{}}), 0)
			close(responses)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", mime)
				if r.Header.Get("If-None-Match") == "new" {
					w.Header().Set("ETag", "empty")
				} else {
					w.Header().Set("ETag", "new")
				}
				_, _ = w.Write(<-responses)
			}))
			defer srv.Close()
			c, err := New(&conf.NodeConfig{APIHost: srv.URL})
			if err != nil {
				t.Fatal(err)
			}
			c.userEtag = "old"
			for range 2 {
				if users, err := c.GetUserList(context.Background()); err == nil || users != nil || c.userEtag != "old" {
					t.Fatalf("unusable list: users=%v err=%v etag=%q", users, err, c.userEtag)
				}
			}
			users, err := c.GetUserList(context.Background())
			if err != nil || !slices.Equal(users, []UserInfo{first, last}) || c.userEtag != "new" {
				t.Fatalf("mixed list: users=%v err=%v etag=%q", users, err, c.userEtag)
			}
			users, err = c.GetUserList(context.Background())
			if err != nil || users == nil || len(users) != 0 || c.userEtag != "empty" {
				t.Fatalf("empty snapshot: users=%#v err=%v etag=%q", users, err, c.userEtag)
			}
			if _, err = c.GetUserList(context.Background()); err == nil || c.userEtag != "empty" {
				t.Fatalf("accepted trailing data or changed ETag: %v %q", err, c.userEtag)
			}
		})
	}
}
