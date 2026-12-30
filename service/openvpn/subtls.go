package openvpn

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/shenaba/2s-ui/config"
)

// SubTLSCertPaths is where the subscription port's self-signed pair lives,
// inside the data directory's cert folder so it survives restarts alongside
// the ACME material.
func SubTLSCertPaths() (crtPath string, keyPath string) {
	base := config.GetCertFolderPath()
	return filepath.Join(base, "sub-selfsigned.crt"), filepath.Join(base, "sub-selfsigned.key")
}

// EnsureSubTLS makes sure the subscription port has TLS material (spec §5.7).
// It returns the existing pair when present, generates a 10-year self-signed
// certificate otherwise, and reports whether it had to create one.
//
// The CN/SAN carry the host's best-known address: the outbound interface's IP
// (no packet is sent — a UDP connect only picks a route). Pritunl skips
// certificate validation for URL hosts that are IPs anyway, so this is
// informative rather than load-bearing; what IS load-bearing is that the
// panel's `subDomain` stays EMPTY, or the sub server's SNI check would refuse
// IP access (spec §7.4).
func EnsureSubTLS() (crtPath, keyPath string, err error) {
	crtPath, keyPath = SubTLSCertPaths()
	if exists(crtPath) && exists(keyPath) {
		return crtPath, keyPath, nil
	}
	if err = os.MkdirAll(filepath.Dir(crtPath), 0700); err != nil {
		return "", "", err
	}

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return "", "", err
	}
	ip := outboundIP()
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: ip},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().AddDate(10, 0, 0),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP(ip)},
		DNSNames:     []string{"localhost"},
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		return "", "", err
	}
	keyDER, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return "", "", err
	}

	if err = writePEM(crtPath, &pem.Block{Type: "CERTIFICATE", Bytes: der}, 0700); err != nil {
		return "", "", err
	}
	if err = writePEM(keyPath, &pem.Block{Type: "EC PRIVATE KEY", Bytes: keyDER}, 0700); err != nil {
		return "", "", err
	}
	return crtPath, keyPath, nil
}

// outboundIP returns the address the host would source its traffic from, by
// asking the kernel for the route (UDP "connect" sends nothing).
func outboundIP() string {
	conn, err := net.Dial("udp", "8.8.8.8:53")
	if err == nil {
		defer conn.Close()
		if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok && addr.IP != nil && !addr.IP.IsLoopback() {
			return addr.IP.String()
		}
	}
	if addrs, err := net.InterfaceAddrs(); err == nil {
		for _, a := range addrs {
			if ipnet, ok := a.(*net.IPNet); ok && !ipnet.IP.IsLoopback() && ipnet.IP.To4() != nil {
				return ipnet.IP.String()
			}
		}
	}
	return "127.0.0.1"
}
