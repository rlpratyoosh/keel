package execx

import (
	"os"
	"sync"
)

const maxTailBytes = 16 * 1024

type ringBuffer struct {
	mu   sync.Mutex
	buf  []byte
	pos  int
	full bool
}

func newRingBuffer(limit int) *ringBuffer {
	if limit < 0 {
		limit = 0
	}
	return &ringBuffer{buf: make([]byte, limit)}
}

func (r *ringBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if n == 0 {
		return 0, nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()

	limit := len(r.buf)
	if limit == 0 {
		return n, nil
	}
	if n >= limit {
		copy(r.buf, p[n-limit:])
		r.pos = 0
		r.full = true
		return n, nil
	}
	first := copy(r.buf[r.pos:], p)
	if first < n {
		copy(r.buf, p[first:])
	}
	r.pos += n
	if r.pos >= limit {
		r.pos -= limit
		r.full = true
	}
	return n, nil
}

func (r *ringBuffer) Bytes() []byte {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.full {
		out := make([]byte, r.pos)
		copy(out, r.buf[:r.pos])
		return out
	}
	out := make([]byte, len(r.buf))
	first := copy(out, r.buf[r.pos:])
	copy(out[first:], r.buf[:r.pos])
	return out
}

type lockedLogFile struct {
	mu   sync.Mutex
	file *os.File
}

func (l *lockedLogFile) Write(p []byte) (int, error) {
	if l == nil || l.file == nil {
		return len(p), nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.file.Write(p)
}

type teeTailWriter struct {
	log   *lockedLogFile
	extra *lockedLogFile
	tail  *ringBuffer
}

func (w *teeTailWriter) Write(p []byte) (int, error) {
	if w.tail != nil {
		if _, err := w.tail.Write(p); err != nil {
			return 0, err
		}
	}
	if w.extra != nil {
		if _, err := w.extra.Write(p); err != nil {
			return 0, err
		}
	}
	if w.log != nil {
		return w.log.Write(p)
	}
	return len(p), nil
}
