package host

import (
	"bytes"
	"io"
	"sync"
	"time"
)

// A subprocess can split one line across writes or send several at once.
type timestampWriter struct {
	out     io.Writer
	mu      sync.Mutex
	partial bool
}

func timed(out io.Writer) *timestampWriter { return &timestampWriter{out: out} }

func (w *timestampWriter) Write(p []byte) (int, error) {
	return w.writeAt(p, time.Now())
}

func (w *timestampWriter) writeAt(p []byte, stamp time.Time) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	var buf bytes.Buffer
	n := len(p)
	for len(p) > 0 {
		if !w.partial {
			buf.WriteString(stamp.Local().Format("[15:04:05] "))
		}
		line, rest, found := bytes.Cut(p, []byte("\n"))
		buf.Write(line)
		if found {
			buf.WriteByte('\n')
		}
		w.partial = !found
		p = rest
	}
	if _, err := buf.WriteTo(w.out); err != nil {
		return 0, err
	}
	return n, nil
}
