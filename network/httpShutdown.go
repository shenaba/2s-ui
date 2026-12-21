package network

import (
	"context"
	"errors"
	"net/http"
	"time"
)

// ShutdownHTTPServer lets active requests finish until the deadline. After
// that, close the server's active connections as well as its listener. Merely
// closing the listener leaves those requests alive across an in-process
// restart. Hijacked WebSockets are managed separately by the panel's hub.
func ShutdownHTTPServer(server *http.Server, timeout time.Duration) error {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := server.Shutdown(ctx); err != nil {
		return errors.Join(err, server.Close())
	}
	return nil
}
