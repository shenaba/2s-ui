package service

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

func TestApplyOutboundToNode(t *testing.T) {
	_, out := policyPanel(t)
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if r.Method != http.MethodPost || r.URL.Path != "/panel/apiv2/applyOutboundPolicy" || r.Header.Get("Token") != "node-token" {
			t.Error("unexpected destination, method or token")
			http.Error(w, "", http.StatusForbidden)
			return
		}
		var p OutboundPolicy
		data := r.PostFormValue("data")
		if len(r.PostForm) != 1 || json.Unmarshal([]byte(data), &p) != nil || p.Tag != "web" || p.Password != "old" ||
			strings.Contains(data, "connect_timeout") || (len(p.Rules) == 1) != (n == 1) {
			t.Error("unexpected policy fields or rules block")
		}
		switch n {
		case 1:
			fmt.Fprint(w, `{"success":true,"obj":{"changed":true}}`)
		case 2:
			fmt.Fprint(w, `{"success":false,"msg":"secret echoed by node"}`)
		case 3:
			fmt.Fprintf(w, `{"success":false,"msg":%q}`, errPolicyTarget.Error())
		case 4:
			fmt.Fprint(w, `{"success":true,"obj":{}}`)
		case 5:
			// The old apiv2 handler builds this with common.NewError.
			fmt.Fprint(w, `{"success":false,"msg":"failed: unknown action:  applyOutboundPolicy\n"}`)
		case 6:
			http.NotFound(w, r)
		default:
			http.Redirect(w, r, "/unexpected", http.StatusTemporaryRedirect)
		}
	}))
	defer server.Close()
	node := model.Node{
		Name: "target", Enable: true, BaseUrl: server.URL, WebPath: "panel", Token: "node-token",
		CertPin: fmt.Sprintf("%x", sha256.Sum256(server.Certificate().Raw)), Insecure: true,
	}
	db := database.GetDB()
	if err := db.Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	var svc NodeSyncService
	if changed, err := svc.ApplyOutboundToNode(node.Id, out.Id, true); err != nil || !changed {
		t.Fatalf("apply: changed=%v err=%v", changed, err)
	}
	for _, failure := range []string{"echoed secret", "known error", "missing result", "old node", "missing API", "redirect"} {
		changed, err := svc.ApplyOutboundToNode(node.Id, out.Id, false)
		if changed || err == nil || strings.Contains(err.Error(), "secret") || (failure == "known error" && err != errPolicyTarget) {
			t.Errorf("%s: changed=%v err=%v", failure, changed, err)
		} else if (failure == "old node" || failure == "missing API") && !strings.Contains(strings.ToLower(err.Error()), "upgrade") {
			t.Errorf("%s: missing upgrade guidance: %v", failure, err)
		}
	}
	for _, update := range []map[string]any{
		{"enable": false},
		{"enable": true, "token": ""},
		{"token": "node-token", "cert_pin": strings.Repeat("0", 64)},
		{"token": "node-token", "cert_pin": ""},
		{"insecure": false, "base_url": "http://example.invalid"},
	} {
		if err := db.Model(&model.Node{}).Where("id = ?", node.Id).Updates(update).Error; err != nil {
			t.Fatal(err)
		}
		if _, err := svc.ApplyOutboundToNode(node.Id, out.Id, false); err == nil {
			t.Errorf("accepted invalid node settings %v", update)
		}
	}
	if calls.Load() != 7 {
		t.Errorf("unexpected number of node requests: %d", calls.Load())
	}
}

func TestWireGuardRoutesOnlySendTagAndRules(t *testing.T) {
	_, ep := wireGuardPanel(t)
	var calls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		data := r.PostFormValue("data")
		want := json.RawMessage(`{"tag":"wg","rules":[{"outbound":"wg","auth_user":"client","domain":"old.example"}]}`)
		if r.Method != http.MethodPost || r.URL.Path != "/panel/apiv2/applyWireGuardRoutes" || r.Header.Get("Token") != "node-token" ||
			len(r.PostForm) != 1 || !jsonEqual([]byte(data), want) {
			t.Error("unexpected destination, token or WireGuard payload")
		}
		fmt.Fprint(w, `{"success":false,"msg":"failed: unknown action:  applyWireGuardRoutes\n"}`)
	}))
	defer server.Close()
	node := model.Node{
		Name: "target", Enable: true, BaseUrl: server.URL, WebPath: "panel", Token: "node-token",
		CertPin: fmt.Sprintf("%x", sha256.Sum256(server.Certificate().Raw)),
	}
	if err := database.GetDB().Create(&node).Error; err != nil {
		t.Fatal(err)
	}
	changed, err := (&NodeSyncService{}).ApplyWireGuardRoutesToNode(node.Id, ep.Id)
	if changed || err == nil || !strings.Contains(err.Error(), "Upgrade") || calls.Load() != 1 {
		t.Fatalf("expected old node rejection without fallback, changed=%v err=%v", changed, err)
	}
}
