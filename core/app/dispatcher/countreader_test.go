package dispatcher

import (
	"bytes"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"testing/iotest"
	"time"

	"github.com/xtls/xray-core/common/buf"
)

// QUIC streams return the final bytes together with io.EOF.
func TestLastBytesArriveWithEOF(t *testing.T) {
	want := bytes.Repeat([]byte("v2node"), 5000)
	for name, sniffed := range map[string]bool{"sniffed": true, "plain": false} {
		t.Run(name, func(t *testing.T) {
			for _, data := range [][]byte{want[:100], want} {
				var count atomic.Int64
				var reader buf.TimeoutReader = &CounterReader{
					Reader:  &buf.TimeoutWrapperReader{Reader: buf.NewReader(iotest.DataErrReader(bytes.NewReader(data)))},
					Counter: &count,
				}
				if sniffed {
					cached := &cachedReader{reader: reader}
					payload := buf.New()
					defer payload.Release()
					if err := cached.Cache(payload, time.Second); err != nil {
						t.Fatal(err)
					}
					reader = cached
				}
				var got bytes.Buffer
				if err := buf.Copy(reader, buf.NewWriter(&got)); err != nil {
					t.Fatal(err)
				}
				if !bytes.Equal(got.Bytes(), data) || count.Load() != int64(len(data)) {
					t.Fatalf("sent %d bytes, forwarded %d, counted %d", len(data), got.Len(), count.Load())
				}
				if _, err := reader.ReadMultiBuffer(); !errors.Is(err, io.EOF) {
					t.Fatalf("after the end: %v", err)
				}
			}
		})
	}
}
