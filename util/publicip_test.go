package util

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func answering(t *testing.T, status int, body string, delay time.Duration) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if delay > 0 {
			select {
			case <-time.After(delay):
			case <-r.Context().Done():
				return
			}
		}
		w.WriteHeader(status)
		_, _ = w.Write([]byte(body))
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

func TestLookupPublicIPTakesTheFirstValidAnswer(t *testing.T) {
	services := []string{
		answering(t, http.StatusOK, "<html>captive portal</html>", 0),
		answering(t, http.StatusOK, "10.0.0.1\n", 0),                  // private
		answering(t, http.StatusOK, "2001:db8::1\n", 0),               // wrong family
		answering(t, http.StatusServiceUnavailable, "203.0.113.9", 0), // not 200
		answering(t, http.StatusOK, "203.0.113.7\n", 50*time.Millisecond),
		answering(t, http.StatusOK, "198.51.100.1\n", 3*time.Second), // loses
	}
	start := time.Now()
	addr, err := LookupPublicIP(context.Background(), 4, services)
	if err != nil {
		t.Fatal(err)
	}
	if addr.String() != "203.0.113.7" {
		t.Fatalf("got %s, want 203.0.113.7", addr)
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("waited for the slow service: %s", time.Since(start))
	}
}

func TestLookupPublicIPRefusesWhatIsNotAPublicAddress(t *testing.T) {
	for _, tc := range []struct {
		family int
		body   string
	}{
		{4, "192.168.1.2"},
		{4, "127.0.0.1"},
		{4, "2001:db8::1"},
		{6, "203.0.113.7"},
		{6, "::ffff:203.0.113.7"}, // an IPv4 answer dressed as IPv6
		{6, "fd00::1"},
		{6, "fe80::1"},
		{4, strings.Repeat("1", 100)},
		{4, ""},
	} {
		// fetchPublicIP with a plain client: the test server is IPv4 only, and
		// what is under test here is the answer check, not the dial.
		srv := answering(t, http.StatusOK, tc.body, 0)
		client := &http.Client{Timeout: 2 * time.Second}
		if _, err := fetchPublicIP(context.Background(), client, srv, tc.family); err == nil {
			t.Errorf("IPv%d answer %q accepted", tc.family, tc.body)
		}
	}
}

func TestFetchPublicIPAcceptsIPv6(t *testing.T) {
	srv := answering(t, http.StatusOK, "2001:db8:85a3::7334\n", 0)
	addr, err := fetchPublicIP(context.Background(), &http.Client{}, srv, 6)
	if err != nil {
		t.Fatal(err)
	}
	if addr.String() != "2001:db8:85a3::7334" {
		t.Fatalf("got %s", addr)
	}
}

// The family is decided by the dial: an IPv6 question cannot be answered by a
// server reached over IPv4, whatever it says.
func TestLookupPublicIPDialsTheFamilyAsked(t *testing.T) {
	srv := answering(t, http.StatusOK, "2001:db8::1", 0) // listens on 127.0.0.1
	if addr, err := LookupPublicIP(context.Background(), 6, []string{srv}); err == nil {
		t.Fatalf("IPv6 lookup answered over IPv4: %s", addr)
	}
}

func TestLookupPublicIPHonoursTheDeadline(t *testing.T) {
	srv := answering(t, http.StatusOK, "203.0.113.7", 10*time.Second)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	start := time.Now()
	if _, err := LookupPublicIP(ctx, 4, []string{srv}); err == nil {
		t.Fatal("no error past the deadline")
	}
	if time.Since(start) > 2*time.Second {
		t.Fatalf("deadline not honoured: %s", time.Since(start))
	}
}

func TestLookupPublicIPRefusesAnUnknownFamily(t *testing.T) {
	if _, err := LookupPublicIP(context.Background(), 5, []string{"https://example.invalid"}); err == nil {
		t.Fatal("family 5 accepted")
	}
}
