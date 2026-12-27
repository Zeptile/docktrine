package docktrine

import (
	"errors"
	"io"
	"net/http"

	"github.com/caddyserver/caddy/v2/modules/caddyhttp"
)

// serveNoting hands a request on and calls note once, with the status it's
// answered with: when the answer starts, so a download, an event stream or
// a WebSocket doesn't hold it back, or when the handler returns without one.
func serveNoting(w http.ResponseWriter, r *http.Request, next caddyhttp.Handler, note func(status int)) error {
	n := &noter{ResponseWriterWrapper: &caddyhttp.ResponseWriterWrapper{ResponseWriter: w}, note: note}
	// Deferred: reverse_proxy panics to cut a connection
	status := http.StatusBadGateway
	defer func() { n.started(status) }()
	err := next.ServeHTTP(n, r)
	if err == nil {
		// Nothing written: net/http sends a 200
		status = http.StatusOK
		return nil
	}
	// Caddy answers with the error's status after we return
	status = http.StatusInternalServerError
	var he caddyhttp.HandlerError
	if errors.As(err, &he) && he.StatusCode != 0 {
		status = he.StatusCode
	}
	return err
}

// noter notes when an answer starts and with which status.
type noter struct {
	*caddyhttp.ResponseWriterWrapper
	note func(status int)
	done bool
}

func (n *noter) started(status int) {
	if !n.done {
		n.done = true
		n.note(status)
	}
}

func (n *noter) WriteHeader(status int) {
	// 103 Early Hints and the like come before the answer; 101 is one
	if status >= 200 || status == http.StatusSwitchingProtocols {
		n.started(status)
	}
	n.ResponseWriterWrapper.WriteHeader(status)
}

func (n *noter) Write(p []byte) (int, error) {
	n.started(http.StatusOK)
	return n.ResponseWriterWrapper.Write(p)
}

func (n *noter) ReadFrom(r io.Reader) (int64, error) {
	n.started(http.StatusOK)
	return n.ResponseWriterWrapper.ReadFrom(r)
}
