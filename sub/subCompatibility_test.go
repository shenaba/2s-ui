package sub

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util"
	"gopkg.in/yaml.v3"
)

func TestSubscriptionRulesDropUnavailableJSONOutbounds(t *testing.T) {
	setupSubDB(t)
	seedLocalIPv6Client(t, "local", "")
	seedEmptyClient(t, "empty")
	setSubJsonExt(t, `{
		"final":"v6-in",
		"outbound_groups":[{"type":"selector","tag":"block","outbounds":["direct"]}],
		"rules":[
			{"action":"sniff"},
			{"type":"logical","mode":"and","rules":[{"network":"udp"}],"outbound":"v6-in"},
			{"domain_suffix":["example.org"],"outbound":"block"},
			{"domain_suffix":["reject.example.org"],"action":"reject"}
		]
	}`)
	for _, id := range []string{"local", "empty"} {
		t.Run(id, func(t *testing.T) {
			raw, outbounds, route := subJson(t, id)
			if outbounds["block"].Type != "selector" {
				t.Fatal("lost custom block group")
			}
			rules, _ := route["rules"].([]interface{})
			wantFinal, count := "v6-in", 4
			if id == "empty" {
				wantFinal, count = "proxy", 3
			}
			if route["final"] != wantFinal || len(rules) != count {
				t.Fatalf("unexpected route: %v", route)
			}
			buildSingBox(t, raw)
		})
	}
}

func TestSubscriptionClashPrunesMissingNamesAndPreservesProviders(t *testing.T) {
	setupSubDB(t)
	if err := database.GetDB().Create(&model.Setting{Key: "subClashNoDefGrp", Value: "true"}).Error; err != nil {
		t.Fatal(err)
	}
	const template = `mode: rule
proxies:
  - {name: own, type: socks5, server: 192.0.2.9, port: 1080}
proxy-groups:
  - name: Fallback
    type: select
    proxies: [gone]
  - name: Main
    type: select
    proxies: [gone, generated, Fallback, own, DIRECT, all]
  - name: UseProvider
    type: select
    use: [remote]
    proxies: [gone]
rules:
  - DOMAIN-SUFFIX,test.example,gone
  - AND,((DOMAIN,test.example),(NETWORK,UDP)),Main
  - IP-CIDR,192.0.2.9/32,gone,no-resolve
  - GEOIP,Private,DIRECT
  - SUB-RULE,(NETWORK,TCP),nested
  - MATCH,OperatorFallback
sub-rules:
  nested:
    - DOMAIN,test.example,gone
    - MATCH,Main
`
	outbounds := []map[string]interface{}{{"type": "trojan", "tag": "generated", "server": "192.0.2.1", "server_port": 443, "password": "secret"}}
	result, err := (&ClashService{}).ConvertToClashMeta(&outbounds, template)
	if err != nil {
		t.Fatal(err)
	}
	var cfg struct {
		Groups []struct {
			Name         string
			Proxies, Use []string
		} `yaml:"proxy-groups"`
		Rules    []string            `yaml:"rules"`
		SubRules map[string][]string `yaml:"sub-rules"`
	}
	if err := yaml.Unmarshal([]byte(result), &cfg); err != nil {
		t.Fatal(err)
	}
	if len(cfg.Groups) != 3 || !reflect.DeepEqual(cfg.Groups[0].Proxies, []string{"generated"}) ||
		!reflect.DeepEqual(cfg.Groups[1].Proxies, []string{"generated", "Fallback", "own", "DIRECT", "all"}) ||
		len(cfg.Groups[2].Proxies) != 0 || !reflect.DeepEqual(cfg.Groups[2].Use, []string{"remote"}) {
		t.Fatalf("unexpected groups: %v\n%s", cfg.Groups, result)
	}
	wantRules := []string{"AND,((DOMAIN,test.example),(NETWORK,UDP)),Main", "GEOIP,Private,DIRECT",
		"SUB-RULE,(NETWORK,TCP),nested", "MATCH,OperatorFallback"}
	if !reflect.DeepEqual(cfg.Rules, wantRules) || !reflect.DeepEqual(cfg.SubRules["nested"], []string{"MATCH,Main"}) {
		t.Fatalf("unexpected rules: %v, %v", cfg.Rules, cfg.SubRules)
	}
}

func TestClashConvertsExternalLeafCertificatePins(t *testing.T) {
	setupSubDB(t)
	const tag = "node"
	pin := strings.Repeat("AB:", 31) + "AB"
	want := strings.Repeat("ab", 32)
	for _, tc := range []struct{ raw, fingerprint string }{
		{"hysteria2://secret@example.com:443/?insecure=1&pinSHA256=" + pin + "#" + tag, want},
		{"trojan://secret@example.com:443?allowInsecure=1&pcs=" + pin + "#" + tag, want},
		{"https://user:secret@example.com:443?insecure=1&pcs=" + pin + "#" + tag, want},
		{"hysteria2://secret@example.com:443/?insecure=1&pinSHA256=abcd#" + tag, ""},
	} {
		ordinary, _, err := util.GetOutbound(tc.raw, 0)
		if err != nil {
			t.Fatal(err)
		}
		if tls := (*ordinary)["tls"].(map[string]interface{}); tls["insecure"] != nil || tls[util.ClashCertificateFingerprintKey] != nil {
			t.Errorf("sing-box should retain CA check: %v", tls)
		}
		clash, _, err := util.GetOutboundForClash(tc.raw, 0)
		if err != nil {
			t.Fatal(err)
		}
		outbounds := []map[string]interface{}{*clash}
		result, err := (&ClashService{}).ConvertToClashMeta(&outbounds, basicClashConfig)
		if err != nil {
			t.Fatal(err)
		}
		proxy := clashProxy(t, result, tag)
		if util.AsString(proxy["fingerprint"]) != tc.fingerprint || proxy["skip-cert-verify"] != nil {
			t.Errorf("unexpected Clash TLS: %v", proxy)
		}
	}
}

func TestClashUsesMatchingLocalLeafCertificate(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{SerialNumber: big.NewInt(1), DNSNames: []string{"vpn.example"},
		NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	pemCert := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	server, err := json.Marshal(map[string]interface{}{"certificate": pemCert})
	if err != nil {
		t.Fatal(err)
	}
	row := &model.Tls{Server: server}
	matching := map[string]interface{}{"certificate_public_key_sha256": []string{util.CertPublicKeySha256(pemCert)}}
	mismatch := map[string]interface{}{"certificate_public_key_sha256": []string{"unrelated-public-key"}}
	restoreClashCertificateFingerprint(matching, row)
	restoreClashCertificateFingerprint(mismatch, row)
	if matching[util.ClashCertificateFingerprintKey] != util.CertSha256Hex(pemCert) || mismatch[util.ClashCertificateFingerprintKey] != nil {
		t.Fatalf("unexpected fingerprints for matching or unrelated public-key pins")
	}
	entry := &subEntry{
		protocol: "trojan", inTag: "local", clashCertificatePin: true,
		outbound: map[string]interface{}{"tls": matching},
		addrs:    []map[string]interface{}{{"tls": mismatch}},
	}
	if tls := addrCopies(entry, "")[0].outs[0]["tls"].(map[string]interface{}); tls[util.ClashCertificateFingerprintKey] != nil {
		t.Fatalf("address inherited fingerprint for a different key: %v", tls)
	}
}
