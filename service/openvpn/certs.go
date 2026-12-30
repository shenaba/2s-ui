package openvpn

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/shenaba/2s-ui/config"
)

// Avoid issuing two different key pairs on concurrent first downloads.
var materialMu sync.Mutex

func validName(s string) bool {
	return s != "" && s != "." && s != ".." && !strings.ContainsAny(s, "/\\\x00\r\n")
}

// certPaths returns the on-disk home of the OpenVPN PKI, relative to the
// panel's data directory so it is covered by the same volume mount as the
// database.
func certPaths() string {
	return filepath.Join(config.GetDBFolderPath(), "openvpn")
}

// writePEM writes one PEM block with the mode a private key or a public
// certificate should keep. Keys are 0600: they must never be world-readable,
// and nothing here runs as an unprivileged user (the panel itself is root,
// and dropping OpenVPN to `nobody` would take the connect hook's database
// access with it).
func writePEM(path string, block *pem.Block, dirPerm os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(path), dirPerm); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	defer f.Close()
	return pem.Encode(f, block)
}

func loadPEMBlock(path string, wantType string) (*pem.Block, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(data)
	if block == nil {
		return nil, fmt.Errorf("no PEM block in %s", path)
	}
	if block.Type != wantType {
		return nil, fmt.Errorf("%s: want %q, got %q", path, wantType, block.Type)
	}
	return block, nil
}

func newSerial() (*big.Int, error) {
	limit := new(big.Int).Lsh(big.NewInt(1), 128)
	return rand.Int(rand.Reader, limit)
}

// EnsureCA generates the OpenVPN CA (RSA 4096, 10 years) on first use. The
// private key only ever lives on the machine that ran this function: nodes
// receive ca.crt and client certificate copies, never ca.key (spec §7.5).
func EnsureCA() (crtPath string, keyPath string, err error) {
	materialMu.Lock()
	defer materialMu.Unlock()
	base := certPaths()
	crtPath = filepath.Join(base, "ca.crt")
	keyPath = filepath.Join(base, "ca.key")

	if _, err = os.Stat(crtPath); err == nil {
		if _, err = os.Stat(keyPath); err == nil {
			return crtPath, keyPath, nil
		}
		return "", "", fmt.Errorf("%s exists but %s is missing: restore the key or wipe both", crtPath, keyPath)
	}

	if !os.IsNotExist(err) {
		return "", "", err
	}
	if _, err = os.Stat(keyPath); err == nil {
		return "", "", fmt.Errorf("CA key exists but its certificate is missing; restore the certificate")
	} else if !os.IsNotExist(err) {
		return "", "", err
	}
	key, err := rsa.GenerateKey(rand.Reader, 4096)
	if err != nil {
		return "", "", err
	}

	serial, err := newSerial()
	if err != nil {
		return "", "", err
	}
	tpl := &x509.Certificate{
		SerialNumber:          serial,
		Subject:               pkix.Name{CommonName: "2s-ui OpenVPN CA"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().AddDate(10, 0, 0),
		IsCA:                  true,
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return "", "", err
	}

	if err = writePEM(crtPath, &pem.Block{Type: "CERTIFICATE", Bytes: der}, 0755); err != nil {
		return "", "", err
	}
	if err = writePEM(keyPath, pemBlockForKey(key), 0755); err != nil {
		return "", "", err
	}
	return crtPath, keyPath, nil
}

func pemBlockForKey(key *rsa.PrivateKey) *pem.Block {
	return &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)}
}

// signedLeaf issues one leaf certificate from the panel's CA. caKey must be
// the unencrypted PKCS#1 key on disk; callers on nodes never get here (they
// have no ca.key and must not).
func signedLeaf(commonName string, isServer bool, key *rsa.PrivateKey) ([]byte, error) {
	caBlock, err := loadPEMBlock(filepath.Join(certPaths(), "ca.crt"), "CERTIFICATE")
	if err != nil {
		return nil, err
	}
	caCert, err := x509.ParseCertificate(caBlock.Bytes)
	if err != nil {
		return nil, err
	}
	caKeyBlock, err := loadPEMBlock(filepath.Join(certPaths(), "ca.key"), "RSA PRIVATE KEY")
	if err != nil {
		return nil, err
	}
	caKey, err := x509.ParsePKCS1PrivateKey(caKeyBlock.Bytes)
	if err != nil {
		return nil, err
	}

	serial, err := newSerial()
	if err != nil {
		return nil, err
	}
	ku := x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment
	eku := []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	if isServer {
		eku = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
	}
	tpl := &x509.Certificate{
		SerialNumber: serial,
		Subject:      pkix.Name{CommonName: commonName},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(10, 0, 0),
		KeyUsage:     ku,
		ExtKeyUsage:  eku,
	}
	// The server certificate gets a SAN too: OpenVPN 2.7's verify-x509-name
	// checks the name against SAN first when one is present, and some client
	// builds refuse a server certificate with no SAN at all.
	if isServer {
		tpl.DNSNames = []string{commonName}
	}
	return x509.CreateCertificate(rand.Reader, tpl, caCert, &key.PublicKey, caKey)
}

// EnsureServerCert makes sure the server certificate for one inbound
// (CN = tag) exists, generating it on first use.
func EnsureServerCert(tag string) error {
	if !validTag(tag) {
		return fmt.Errorf("invalid OpenVPN tag")
	}
	materialMu.Lock()
	defer materialMu.Unlock()
	base := certPaths()
	crtPath := filepath.Join(base, "server", tag+".crt")
	keyPath := filepath.Join(base, "server", tag+".key")
	if exists(crtPath) && exists(keyPath) {
		return nil
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	der, err := signedLeaf(tag, true, key)
	if err != nil {
		return err
	}
	if err = writePEM(crtPath, &pem.Block{Type: "CERTIFICATE", Bytes: der}, 0755); err != nil {
		return err
	}
	return writePEM(keyPath, pemBlockForKey(key), 0755)
}

// EnsureClientCert makes sure one client's certificate (CN = client name)
// exists, generating it on first use. Called from the subscription endpoint
// and the connect hook, both of which can run before the panel ever touched
// this client through the OpenVPN form.
func EnsureClientCert(name string) error {
	materialMu.Lock()
	defer materialMu.Unlock()
	if !validName(name) {
		return fmt.Errorf("invalid client name")
	}
	base := certPaths()
	crtPath := filepath.Join(base, "clients", name+".crt")
	keyPath := filepath.Join(base, "clients", name+".key")
	if exists(crtPath) && exists(keyPath) {
		return nil
	}
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	der, err := signedLeaf(name, false, key)
	if err != nil {
		return err
	}
	if err = writePEM(crtPath, &pem.Block{Type: "CERTIFICATE", Bytes: der}, 0755); err != nil {
		return err
	}
	return writePEM(keyPath, pemBlockForKey(key), 0755)
}

// ReadClientPEMs returns the client certificate and key as PEM text, for
// inlining into a generated .ovpn profile.
func ReadClientPEMs(name string) (certPEM string, keyPEM string, err error) {
	if !validName(name) {
		return "", "", fmt.Errorf("invalid client name")
	}
	base := certPaths()
	crt, err := os.ReadFile(filepath.Join(base, "clients", name+".crt"))
	if err != nil {
		return "", "", err
	}
	key, err := os.ReadFile(filepath.Join(base, "clients", name+".key"))
	if err != nil {
		return "", "", err
	}
	return string(crt), string(key), nil
}

// tlsCryptPath is where the shared control-channel key lives.
func tlsCryptPath() string {
	return filepath.Join(certPaths(), "tls-crypt.key")
}

// EnsureTLSCryptKey generates the static key used by --tls-crypt on first
// use.
//
// Why this matters more than it looks: without it OpenVPN's control channel
// is a plain TLS handshake prefixed by an OpenVPN opcode byte, in the clear,
// on the first packet. A DPI box reads one packet and knows exactly what it
// is looking at — which is consistent with what we measured on port 443
// (handshake completes, connection is reset ~80s later, then every new SYN is
// black-holed). With --tls-crypt the whole control channel, opcode included,
// is wrapped in a keyed HMAC+CTR stream: the first packet looks like uniform
// noise, so there is nothing to fingerprint and nothing to classify.
//
// The key is shared by the server and every client profile (v1 rather than
// v2): the panel is the only issuer, so per-client key distribution would
// buy nothing but a much larger profile.
func EnsureTLSCryptKey() (string, error) {
	materialMu.Lock()
	defer materialMu.Unlock()
	path := tlsCryptPath()
	if exists(path) {
		return path, nil
	}

	// The on-disk format OpenVPN expects: 256 random bytes as 16 lines of 32
	// hex characters inside a "Static key V1" PEM block.
	buf := make([]byte, 256)
	if _, err := rand.Read(buf); err != nil {
		return "", err
	}
	var body strings.Builder
	for i := 0; i < 256; i += 16 {
		body.WriteString(hex.EncodeToString(buf[i : i+16]))
		body.WriteString("\n")
	}
	pemText := "-----BEGIN OpenVPN Static key V1-----\n" + body.String() +
		"-----END OpenVPN Static key V1-----\n"

	if err := os.MkdirAll(certPaths(), 0755); err != nil {
		return "", err
	}
	if err := os.WriteFile(path, []byte(pemText), 0600); err != nil {
		return "", err
	}
	return path, nil
}

// ReadTLSCryptKey returns the --tls-crypt key as PEM text for inlining into
// a client profile.
func ReadTLSCryptKey() (string, error) {
	data, err := os.ReadFile(tlsCryptPath())
	if err != nil {
		return "", err
	}
	return string(data), nil
}

// ReadCACert returns the CA certificate PEM text.
func ReadCACert() (string, error) {
	crt, err := os.ReadFile(filepath.Join(certPaths(), "ca.crt"))
	if err != nil {
		return "", err
	}
	return string(crt), nil
}

func exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}
