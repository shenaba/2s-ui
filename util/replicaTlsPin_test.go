package util

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/url"
	"testing"
	"time"

	"github.com/shenaba/2s-ui/database/model"
)

func testSelfSignedCertPEM(t *testing.T) string {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "www.bing.com"},
		DNSNames:     []string{"www.bing.com"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
}

func TestFillOutJsonPreservesLeafPinForReplicaLinks(t *testing.T) {
	certPEM := testSelfSignedCertPEM(t)
	spkiPin := CertPublicKeySha256(certPEM)
	leafPin := CertSha256Hex(certPEM)
	if spkiPin == "" || leafPin == "" {
		t.Fatal("generated certificate produced no fingerprint")
	}
	server, err := json.Marshal(map[string]interface{}{
		"enabled": true, "server_name": "www.bing.com", "certificate": certPEM,
	})
	if err != nil {
		t.Fatal(err)
	}
	client, err := json.Marshal(map[string]interface{}{
		"insecure": true, "certificate_public_key_sha256": []string{spkiPin},
	})
	if err != nil {
		t.Fatal(err)
	}
	nodeInbound := &model.Inbound{
		Type: "anytls", Tag: "anytls-node", TlsId: 1,
		Tls:     &model.Tls{Server: server, Client: client},
		Options: json.RawMessage(`{"listen_port":443}`),
		OutJson: json.RawMessage(`{}`),
	}
	if err := FillOutJson(nodeInbound, "node.example"); err != nil {
		t.Fatal(err)
	}
	var out map[string]interface{}
	if err := json.Unmarshal(nodeInbound.OutJson, &out); err != nil {
		t.Fatal(err)
	}
	tls, _ := out["tls"].(map[string]interface{})
	if got, _ := tls[ClashCertificateFingerprintKey].(string); got != leafPin {
		t.Fatalf("snapshot %s = %q, want leaf pin %q (tls=%v)", ClashCertificateFingerprintKey, got, leafPin, tls)
	}

	nodeID := uint(7)
	replica := &model.Inbound{
		Type: nodeInbound.Type, Tag: nodeInbound.Tag, NodeId: &nodeID,
		Options: nodeInbound.Options, OutJson: nodeInbound.OutJson,
		Addrs: json.RawMessage(`[]`),
	}
	links := LinkGenerator(json.RawMessage(`{"anytls":{"password":"secret"}}`), replica, "master.invalid", "")
	if len(links) != 1 {
		t.Fatalf("got %d links %v, want one", len(links), links)
	}
	u, err := url.Parse(links[0])
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	if q.Get("security") != "tls" || q.Get("insecure") != "1" || q.Get("sni") != "www.bing.com" || q.Get("pcs") != leafPin {
		t.Errorf("replica link lost TLS parameters: %s", links[0])
	}
}

func TestWithTLSLinkPinBackfillsLegacyReplicaSnapshot(t *testing.T) {
	certPEM := testSelfSignedCertPEM(t)
	spkiPin := CertPublicKeySha256(certPEM)
	leafPin := CertSha256Hex(certPEM)
	server, err := json.Marshal(map[string]interface{}{"enabled": true, "certificate": certPEM})
	if err != nil {
		t.Fatal(err)
	}
	legacy := json.RawMessage(`{"type":"anytls","tag":"anytls-node","server":"node.example","server_port":443,` +
		`"tls":{"enabled":true,"server_name":"www.bing.com","insecure":true,` +
		`"certificate_public_key_sha256":["` + spkiPin + `"]}}`)
	enriched := WithTLSLinkPin(legacy, &model.Tls{Server: server})
	var out map[string]interface{}
	if err := json.Unmarshal(enriched, &out); err != nil {
		t.Fatal(err)
	}
	tls, _ := out["tls"].(map[string]interface{})
	if got, _ := tls[ClashCertificateFingerprintKey].(string); got != leafPin {
		t.Errorf("backfilled %s = %q, want %q", ClashCertificateFingerprintKey, got, leafPin)
	}
	if out["server"] != "node.example" || out["server_port"] != float64(443) {
		t.Errorf("enrichment changed the snapshot address: %v", out)
	}
	if again := WithTLSLinkPin(enriched, &model.Tls{Server: server}); string(again) != string(enriched) {
		t.Errorf("enrichment is not idempotent")
	}
}

func TestFillOutJsonDoesNotCarryStaleLeafPin(t *testing.T) {
	certPEM := testSelfSignedCertPEM(t)
	server, err := json.Marshal(map[string]interface{}{"enabled": true, "certificate": certPEM})
	if err != nil {
		t.Fatal(err)
	}
	inbound := &model.Inbound{
		Type: "anytls", Tag: "plain-anytls", TlsId: 1,
		Tls: &model.Tls{
			Server: server,
			Client: json.RawMessage(`{"enabled":true,"pinSHA256":"stale"}`),
		},
		Options: json.RawMessage(`{"listen_port":443}`),
		OutJson: json.RawMessage(`{}`),
	}
	if err := FillOutJson(inbound, "node.example"); err != nil {
		t.Fatal(err)
	}
	var out map[string]interface{}
	if err := json.Unmarshal(inbound.OutJson, &out); err != nil {
		t.Fatal(err)
	}
	tls, _ := out["tls"].(map[string]interface{})
	if _, ok := tls[ClashCertificateFingerprintKey]; ok {
		t.Errorf("stale %s kept without a client public-key pin: %v", ClashCertificateFingerprintKey, tls)
	}
}
