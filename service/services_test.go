package service

import (
	"fmt"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

// An old panel or API client must not reintroduce removed services after
// migration, even while the core is down and cannot validate a hot change.
func TestRemovedServicesRefusedOnSave(t *testing.T) {
	s := maintenanceEnv(t)
	db := database.GetDB()
	live := model.Service{Type: "resolved", Tag: "existing"}
	if err := db.Create(&live).Error; err != nil {
		t.Fatal(err)
	}
	for _, typ := range []string{"ccm", "ocm"} {
		for action, payload := range map[string]string{
			"new":  fmt.Sprintf(`{"type":%q,"tag":"new-%s"}`, typ, typ),
			"edit": fmt.Sprintf(`{"id":%d,"type":%q,"tag":%q}`, live.Id, typ, live.Tag),
		} {
			err := save(t, s, "services", action, payload)
			if err == nil || !strings.Contains(err.Error(), "removed in sing-box 1.14.10") {
				t.Fatalf("%s %s should be refused, got %v", action, typ, err)
			}
		}
	}
	rows, err := s.ServicesService.GetAll()
	if err != nil || len(*rows) != 1 || (*rows)[0]["type"] != live.Type {
		t.Fatalf("a refused save changed the service list: %v, %v", rows, err)
	}
}
