package dispatcher

import (
	"sync/atomic"
	"time"

	"github.com/xtls/xray-core/common/buf"
)

var _ buf.TimeoutReader = (*CounterReader)(nil)

type CounterReader struct {
	Reader  buf.TimeoutReader
	Counter *atomic.Int64

	err error // arrived with the last data, returned on the next read
}

func (c *CounterReader) ReadMultiBufferTimeout(time.Duration) (buf.MultiBuffer, error) {
	if c.err != nil {
		return nil, c.err
	}
	return c.count(c.Reader.ReadMultiBufferTimeout(time.Second))
}

func (c *CounterReader) ReadMultiBuffer() (buf.MultiBuffer, error) {
	if c.err != nil {
		return nil, c.err
	}
	return c.count(c.Reader.ReadMultiBuffer())
}

// QUIC and TLS connections may return the last bytes together with io.EOF.
// Callers drop data that comes with an error, so hand over the data first.
func (c *CounterReader) count(mb buf.MultiBuffer, err error) (buf.MultiBuffer, error) {
	if mb.IsEmpty() {
		return mb, err
	}
	c.Counter.Add(int64(mb.Len()))
	c.err = err
	return mb, nil
}
