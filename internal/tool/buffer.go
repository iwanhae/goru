package tool

import "bytes"

type limitedBuffer struct {
	buf     bytes.Buffer
	limit   int64
	exceeds bool
	onLimit func()
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if b.exceeds {
		return len(p), nil
	}
	remaining := b.limit - int64(b.buf.Len())
	if int64(len(p)) > remaining {
		_, _ = b.buf.Write(p[:remaining])
		b.exceeds = true
		if b.onLimit != nil {
			b.onLimit()
		}
		return len(p), nil
	}
	return b.buf.Write(p)
}

func (b *limitedBuffer) String() string {
	return b.buf.String()
}
