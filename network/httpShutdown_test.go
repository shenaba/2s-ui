package network

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestShutdownHTTPServerClosesActiveRequestAfterDeadline(t *testing.T) {
	active, ended := make(chan struct{}), make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, req *http.Request) {
		close(active)
		<-req.Context().Done()
		close(ended)
	}))
	t.Cleanup(func() {
		_ = server.Config.Close()
		server.Close()
	})
	requestDone := make(chan error, 1)
	go func() {
		resp, err := server.Client().Get(server.URL)
		if resp != nil {
			_ = resp.Body.Close()
		}
		requestDone <- err
	}()
	select {
	case <-active:
	case <-time.After(3 * time.Second):
		t.Fatal("test request never reached the server")
	}
	if err := ShutdownHTTPServer(server.Config, 10*time.Millisecond); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected graceful shutdown to time out, got %v", err)
	}
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("active request survived forced shutdown")
	}
	select {
	case err := <-requestDone:
		if err == nil {
			t.Fatal("client unexpectedly received a response from the closed request")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("client did not notice its connection had been closed")
	}
}
