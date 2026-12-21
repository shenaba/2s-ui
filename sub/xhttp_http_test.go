package sub

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
	"github.com/shenaba/2s-ui/util"
	"gopkg.in/yaml.v3"
)

func TestXHTTPSubscriptionHTTPPipeline(t *testing.T) {
	if err := database.InitDB(filepath.Join(t.TempDir(), "http-smoke.db")); err != nil {
		t.Fatal(err)
	}
	db := database.GetDB()
	sqlDB, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })

	uris, directLinks := fourXHTTPLinks(t)
	plain := strings.Join(uris, "\n")
	const provider = "https://subscriptions.example"
	links := LinkService{fetchExternalLink: func(uri string) string {
		switch uri {
		case provider + "/plain":
			return util.DecodeExternalSubBody(plain)
		case provider + "/base64":
			return util.DecodeExternalSubBody(base64.StdEncoding.EncodeToString([]byte(plain)))
		default:
			t.Errorf("unexpected subscription provider %q", uri)
			return ""
		}
	}}
	linksForURL := func(url string) json.RawMessage {
		data, err := json.Marshal([]Link{{Type: "sub", Uri: url}})
		if err != nil {
			t.Fatal(err)
		}
		return json.RawMessage(data)
	}
	clients := []model.Client{
		{Name: "http-direct", Links: directLinks},
		{Name: "http-plaintext", Links: linksForURL(provider + "/plain")},
		{Name: "http-base64", Links: linksForURL(provider + "/base64")},
	}
	for index := range clients {
		clients[index].Enable = true
		clients[index].Remark = "HTTP smoke test"
		clients[index].Config = json.RawMessage(`{}`)
		clients[index].Inbounds = json.RawMessage(`[]`)
		if err := db.Create(&clients[index]).Error; err != nil {
			t.Fatal(err)
		}
	}

	engine := gin.New()
	assets, err := subscriberAssets()
	if err != nil {
		t.Fatal(err)
	}
	handler := &SubHandler{}
	handler.SubService.LinkService = links
	handler.JsonService.LinkService = links
	handler.ClashService.LinkService = links
	if err := handler.initRouter(engine.Group("/sub"), assets); err != nil {
		t.Fatal(err)
	}
	request := func(t *testing.T, name, query, userAgent string) []byte {
		t.Helper()
		req := httptest.NewRequest(http.MethodGet, "/sub/"+name+query, nil)
		req.Header.Set("User-Agent", userAgent)
		response := httptest.NewRecorder()
		engine.ServeHTTP(response, req)
		if response.Code != http.StatusOK {
			t.Fatalf("%s%s: HTTP %d: %s", name, query, response.Code, response.Body.String())
		}
		for _, header := range []string{"Subscription-Userinfo", "Profile-Update-Interval", "Profile-Title", "Content-Disposition"} {
			if response.Header().Get(header) == "" {
				t.Errorf("%s%s: missing %s", name, query, header)
			}
		}
		return response.Body.Bytes()
	}
	encoded, err := (&SubService{}).GetSubEncode()
	if err != nil {
		t.Fatal(err)
	}

	var directProxies []map[string]interface{}
	var directJSON map[string]interface{}
	for _, client := range clients {
		t.Run(client.Name, func(t *testing.T) {
			var clash struct {
				Proxies []map[string]interface{} `yaml:"proxies"`
			}
			if err := yaml.Unmarshal(request(t, client.Name, "?format=clash", "Clash.Meta"), &clash); err != nil {
				t.Fatal(err)
			}
			if len(clash.Proxies) != 4 {
				t.Fatalf("got %d proxies, want four", len(clash.Proxies))
			}
			for index, proxy := range clash.Proxies {
				host := fmt.Sprintf("test-%d.example", index+1)
				if proxy["network"] != "xhttp" || proxy["tls"] != true || proxy["servername"] != host || proxy["client-fingerprint"] != "firefox" || !reflect.DeepEqual(proxy["alpn"], []interface{}{"h2", "http/1.1"}) {
					t.Fatalf("node %d lost XHTTP/TLS/ALPN: %v", index, proxy)
				}
				opts, ok := proxy["xhttp-opts"].(map[string]interface{})
				if !ok || opts["host"] != host || opts["path"] != "/api/v1/upload" || opts["mode"] != "auto" {
					t.Fatalf("node %d lost XHTTP parameters: %v", index, opts)
				}
				if index != 2 {
					reuse, ok := opts["reuse-settings"].(map[string]interface{})
					if opts["x-padding-bytes"] != "100-1000" || !ok || reuse["max-concurrency"] != "16-32" || reuse["c-max-reuse-times"] != "64-128" {
						t.Fatalf("node %d lost Extra/XMUX: %v", index, opts)
					}
				}
			}
			if directProxies == nil {
				directProxies = clash.Proxies
			} else if !reflect.DeepEqual(clash.Proxies, directProxies) {
				t.Fatal("External Subs HTTP Clash response differs from direct External Links")
			}

			for _, userAgent := range []string{"HTTP-smoke", "Happ/1.0"} {
				raw := request(t, client.Name, "", userAgent)
				if encoded {
					decoded, err := base64.StdEncoding.DecodeString(string(raw))
					if err != nil {
						t.Fatal(err)
					}
					raw = decoded
				}
				if string(raw) != plain {
					t.Fatalf("%s raw/Happ response changed source URIs", userAgent)
				}
			}
			var jsonConfig map[string]interface{}
			if err := json.Unmarshal(request(t, client.Name, "?format=json", "sing-box"), &jsonConfig); err != nil {
				t.Fatal(err)
			}
			if directJSON == nil {
				directJSON = jsonConfig
			} else if !reflect.DeepEqual(jsonConfig, directJSON) {
				t.Fatal("External Subs JSON HTTP response differs from direct External Links")
			}
			var nodeCount int
			for _, value := range jsonConfig["outbounds"].([]interface{}) {
				outbound := value.(map[string]interface{})
				if outbound["type"] != "vless" {
					continue
				}
				nodeCount++
				if transport, _ := outbound["transport"].(map[string]interface{}); len(transport) != 0 {
					t.Fatalf("Clash-only XHTTP fields leaked into ordinary JSON: %v", transport)
				}
			}
			if nodeCount != 4 {
				t.Fatalf("ordinary JSON lost external nodes: %d", nodeCount)
			}
		})
	}
}
