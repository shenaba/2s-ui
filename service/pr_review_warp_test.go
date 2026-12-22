package service

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

func TestReviewWarpAudit(t *testing.T) {
	raw := []byte(`{"type":"warp","private_key":"sample-priv","ext":{"access_token":"sample-token","license_key":"sample-license"}}`)
	masked := string(redactEndpointAudit(raw))
	if strings.Contains(masked, "sample-") {
		t.Errorf("audit contains a credential: %s", masked)
	}
}

// An unchanged license exercises the ordinary WARP edit path without
// contacting the registration service.
func TestWARPHistoryRedactsOnlyAuditCopy(t *testing.T) {
	s := stampEnv(t)
	db := database.GetDB()
	row := model.Endpoint{Type: "warp", Tag: "warp-test", Ext: json.RawMessage(`{"access_token":"test-token","license_key":"test-license","device_id":"device"}`), Options: json.RawMessage(`{}`)}
	if err := db.Create(&row).Error; err != nil {
		t.Fatal(err)
	}
	data := fmt.Sprintf(`{"type":"warp","tag":"warp-test","id":%d,"ext":%s,"private_key":"test-private"}`, row.Id, row.Ext)
	if err := save(t, s, "endpoints", "edit", data); err != nil {
		t.Fatal(err)
	}
	changes := s.GetChanges("test", "endpoints", "10")
	if len(changes) != 1 {
		t.Fatalf("audit entries: %d", len(changes))
	}
	var saved model.Endpoint
	if err := db.First(&saved, row.Id).Error; err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"test-token", "test-license", "test-private"} {
		if strings.Contains(string(changes[0].Obj), secret) || !strings.Contains(string(saved.Ext)+string(saved.Options), secret) {
			t.Fatal("audit and runtime secrets not separated")
		}
	}
}
