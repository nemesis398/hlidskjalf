package web

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"
)

// serveEvents answers the event stream: it writes the Seq of the current
// snapshot at once, then the Seq of every later snapshot, so an open page
// knows when it is out of date. It writes at most one event per
// coalesceEvery: a burst of publishes collapses into one event that carries
// the newest Seq. A comment line every pingEvery keeps the stream alive. It
// returns when the request ends or the server shuts down.
func (s *Server) serveEvents(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-store")
	h.Set("X-Accel-Buffering", "no")

	ctx := r.Context()
	ctrl := http.NewResponseController(w)

	// The channel is taken before the snapshot is read: a publish after the
	// read closes it, so no publish goes unseen.
	changed := s.st.Changed()
	sent := s.st.Current().Seq
	if !writeStream(ctrl, w, "data: "+strconv.FormatUint(sent, 10)+"\n\n") {
		return
	}
	last := time.Now()

	ping := time.NewTicker(s.pingEvery)
	defer ping.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.stop:
			return
		case <-ping.C:
			if !writeStream(ctrl, w, ": ping\n\n") {
				return
			}
		case <-changed:
			if !sleep(ctx, s.stop, s.coalesceEvery-time.Since(last)) {
				return
			}
			changed = s.st.Changed()
			seq := s.st.Current().Seq
			if seq == sent {
				continue
			}
			if !writeStream(ctrl, w, "data: "+strconv.FormatUint(seq, 10)+"\n\n") {
				return
			}
			sent, last = seq, time.Now()
		}
	}
}

// sleep waits for d, or until ctx is done or stop is closed. It says whether
// the wait was over.
func sleep(ctx context.Context, stop <-chan struct{}, d time.Duration) bool {
	t := time.NewTimer(max(d, 0))
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-stop:
		return false
	case <-t.C:
		return true
	}
}

// writeStream writes one piece of the stream and flushes it. It says whether
// the stream is still alive.
func writeStream(ctrl *http.ResponseController, w io.Writer, text string) bool {
	// The server's WriteTimeout would cut the stream; a zero deadline clears
	// it for this response. A writer that knows no deadlines has none to clear.
	if err := ctrl.SetWriteDeadline(time.Time{}); err != nil && !errors.Is(err, http.ErrNotSupported) {
		return false
	}
	if _, err := io.WriteString(w, text); err != nil {
		return false
	}
	return ctrl.Flush() == nil
}
