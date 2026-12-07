package cmd

import (
	"path/filepath"
	"testing"

	"github.com/shenaba/2s-ui/database"
)

// A script has only the exit status to tell a refused change from a stored
// one, so updateSetting has to report a refusal for ParseCmd to exit 1 on.
func TestUpdateSettingReportsARefusedChange(t *testing.T) {
	t.Setenv("SUI_DB_FOLDER", t.TempDir())
	t.Cleanup(func() { _ = database.CloseDBForTest() })

	if !updateSetting(0, "", "", "", false, 0, "") {
		t.Fatal("no flags at all was reported as a failure")
	}
	if !updateSetting(2195, "", "", "", false, 0, "") {
		t.Fatal("a valid port was reported as a failure")
	}
	missing := filepath.Join(t.TempDir(), "missing.pem")
	if updateSetting(0, "", missing, missing, false, 0, "") {
		t.Fatal("a certificate that does not exist was reported as stored")
	}
	if updateSetting(0, "", missing, "", true, 0, "") {
		t.Fatal("-clearCert with -certFile was reported as stored")
	}
	if !updateSetting(0, "", "", "", true, 0, "") {
		t.Fatal("-clearCert alone was reported as a failure")
	}
}
