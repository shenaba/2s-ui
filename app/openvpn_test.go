package app

import (
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/service"
)

func TestInitPreservesHTTPSubscriptions(t *testing.T) {
	t.Setenv("SUI_DB_FOLDER", t.TempDir())
	a := NewApp()
	if err := a.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		service.SetOpenVPNManager(nil)
		if err := database.CloseDBForTest(); err != nil {
			t.Error(err)
		}
	})
	url, err := a.SettingService.GetFinalSubURI("panel.example.org")
	if err != nil || url != "http://panel.example.org:2096/sub/" {
		t.Fatalf("unexpected subscription URL %q, err=%v", url, err)
	}
}
