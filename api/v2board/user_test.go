package panel

import (
	"context"
	"net/http"
	"net/http/httptest"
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
