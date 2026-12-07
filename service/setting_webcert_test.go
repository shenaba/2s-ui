package service

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func writeTestKey(t *testing.T, dir, name string) (*ecdsa.PrivateKey, string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return key, path
}

// writeTestCert writes a self-signed certificate for key into dir/name.
func writeTestCert(t *testing.T, dir, name string, key *ecdsa.PrivateKey) string {
	t.Helper()
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(time.Now().UnixNano()),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// The CLI is what an admin reaches for when the panel is down, so it must not
// store a pair web.go refuses to start on: half a pair, a missing file or a key
// that does not belong to the certificate.
func TestSetWebCertKeepsThePairUsable(t *testing.T) {
	newSettingDB(t)
	s := SettingService{}
	dir := t.TempDir()
	keyA, keyAPath := writeTestKey(t, dir, "a.key")
	certA := writeTestCert(t, dir, "a.crt", keyA)
	certA2 := writeTestCert(t, dir, "a2.crt", keyA)
	_, keyBPath := writeTestKey(t, dir, "b.key")

	expect := func(step, wantCert, wantKey string) {
		t.Helper()
		if cert, key := storedSetting(t, "webCertFile"), storedSetting(t, "webKeyFile"); cert != wantCert || key != wantKey {
			t.Fatalf("%s: stored (%q, %q), want (%q, %q)", step, cert, key, wantCert, wantKey)
		}
	}

	if err := s.SetWebCert(certA, ""); err == nil || !strings.Contains(err.Error(), "both a certificate and a key") {
		t.Fatalf("a certificate without a key: err = %v", err)
	}
	expect("half pair", "", "")

	if err := s.SetWebCert(certA, filepath.Join(dir, "missing.key")); err == nil {
		t.Fatal("a missing key file was accepted")
	}
	expect("missing file", "", "")

	if err := s.SetWebCert(certA, keyBPath); err == nil || !strings.Contains(err.Error(), "do not load") {
		t.Fatalf("a key of another certificate: err = %v", err)
	}
	expect("mismatched pair", "", "")

	if err := s.SetWebCert(certA, keyAPath); err != nil {
		t.Fatalf("a matching pair: %v", err)
	}
	expect("matching pair", certA, keyAPath)

	// Either side alone is checked against the stored other side.
	if err := s.SetWebCert(certA2, ""); err != nil {
		t.Fatalf("a renewed certificate for the stored key: %v", err)
	}
	expect("cert alone", certA2, keyAPath)
	if err := s.SetWebCert("", keyBPath); err == nil {
		t.Fatal("a key that does not match the stored certificate was accepted")
	}
	expect("key alone, mismatched", certA2, keyAPath)

	if err := s.ClearWebCert(); err != nil {
		t.Fatal(err)
	}
	expect("cleared", "", "")
}

// The service resolves a relative path against its own working directory, not
// the shell the command ran in, so the CLI stores it absolute.
func TestSetWebCertStoresAbsolutePaths(t *testing.T) {
	newSettingDB(t)
	dir := t.TempDir()
	key, keyPath := writeTestKey(t, dir, "k.pem")
	writeTestCert(t, dir, "c.pem", key)
	t.Chdir(dir)

	if err := (&SettingService{}).SetWebCert("c.pem", "k.pem"); err != nil {
		t.Fatal(err)
	}
	// t.TempDir may sit behind a symlink (/var -> /private/var on macOS);
	// compare by file, not by spelling.
	for k, want := range map[string]string{"webCertFile": filepath.Join(dir, "c.pem"), "webKeyFile": keyPath} {
		got := storedSetting(t, k)
		if !filepath.IsAbs(got) {
			t.Errorf("%s = %q, want an absolute path", k, got)
		}
		gi, err1 := os.Stat(got)
		wi, err2 := os.Stat(want)
		if err1 != nil || err2 != nil || !os.SameFile(gi, wi) {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

// The CLI warns when a mode means web.go never reads the pair it just stored.
func TestWebCertPairIgnored(t *testing.T) {
	newSettingDB(t)
	s := SettingService{}
	for _, tc := range []struct {
		mode, nginx string
		want        string
	}{
		{"", "", ""},
		{"", "false", ""},
		{"acme", "", "webCertMode"},
		{"", "true", "webNginx"},
		{"acme", "true", "webNginx"},
	} {
		if err := saveSettings(t, settingsBody(t, map[string]string{"webCertMode": tc.mode, "webNginx": tc.nginx})); err != nil {
			t.Fatal(err)
		}
		want := tc.want
		if runtime.GOOS == "windows" && want == "webNginx" {
			want = map[string]string{"acme": "webCertMode", "": ""}[tc.mode]
		}
		got, err := s.WebCertPairIgnored()
		if err != nil {
			t.Fatal(err)
		}
		if (want == "") != (got == "") || !strings.HasPrefix(got, want) {
			t.Errorf("mode %q nginx %q: got %q, want one naming %q", tc.mode, tc.nginx, got, want)
		}
	}
}
