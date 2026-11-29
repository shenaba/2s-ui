package service

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

func pairFiles(t *testing.T) (cert, key string) {
	t.Helper()
	dir := t.TempDir()
	cert, key = filepath.Join(dir, "cert.pem"), filepath.Join(dir, "key.pem")
	for _, p := range []string{cert, key} {
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return cert, key
}

func settingsBody(t *testing.T, kv map[string]string) string {
	t.Helper()
	raw, err := json.Marshal(kv)
	if err != nil {
		t.Fatal(err)
	}
	return string(raw)
}

func storedSetting(t *testing.T, key string) string {
	t.Helper()
	var row model.Setting
	if err := database.GetDB().Where("key = ?", key).Limit(1).Find(&row).Error; err != nil {
		t.Fatal(err)
	}
	return row.Value
}

// Both servers refuse to start with only one of a certificate and key, so a
// save that leaves one of them half set has to be refused while the operator
// can still fix it (upstream #1363).
func TestSaveRejectsHalfCertPair(t *testing.T) {
	cert, key := pairFiles(t)
	for _, side := range certPairSides {
		t.Run(side.name, func(t *testing.T) {
			newSettingDB(t)
			for _, half := range []map[string]string{
				{side.cert: cert, side.key: ""},
				{side.cert: "", side.key: key},
			} {
				err := saveSettings(t, settingsBody(t, half))
				if err == nil || !strings.Contains(err.Error(), "both a certificate and a key") {
					t.Errorf("%v: err = %v, want the half pair refused", half, err)
				}
				if got := storedSetting(t, side.cert) + storedSetting(t, side.key); got != "" {
					t.Errorf("%v: the refused save was stored: %q", half, got)
				}
			}
			for _, whole := range []map[string]string{
				{side.cert: cert, side.key: key},
				{side.cert: "", side.key: ""},
			} {
				if err := saveSettings(t, settingsBody(t, whole)); err != nil {
					t.Errorf("%v: %v", whole, err)
				}
			}
		})
	}
}

// It judges what the save leaves: the other half may already be stored, and
// a save sending only one key completes the pair or breaks it.
func TestSaveCertPairJudgesStoredHalf(t *testing.T) {
	newSettingDB(t)
	cert, key := pairFiles(t)
	if err := saveSettings(t, settingsBody(t, map[string]string{"webCertFile": cert, "webKeyFile": key})); err != nil {
		t.Fatal(err)
	}
	if err := saveSettings(t, settingsBody(t, map[string]string{"webKeyFile": ""})); err == nil {
		t.Error("clearing the key alone left the stored certificate half a pair, and was accepted")
	}
	if err := saveSettings(t, settingsBody(t, map[string]string{"webKeyFile": key})); err != nil {
		t.Errorf("re-saving the key next to its stored certificate: %v", err)
	}
	// Unrelated saves are not checked at all.
	if err := saveSettings(t, settingsBody(t, map[string]string{"subPort": "2097"})); err != nil {
		t.Errorf("an unrelated save: %v", err)
	}
}

// Behind a TLS-terminating proxy, or with ACME issuing the certificate, the
// servers never read the pair, so a stale half of one does not stop them --
// and must not stop the save either. Turning either mode off again is held to
// the pair, since from then on it is read.
func TestSaveCertPairSkipsUnusedModes(t *testing.T) {
	cert, _ := pairFiles(t)
	modes := []map[string]string{{"webCertMode": "acme"}}
	if runtime.GOOS != "windows" {
		modes = append(modes, map[string]string{"webNginx": "true"})
	}
	for _, mode := range modes {
		newSettingDB(t)
		body := map[string]string{"webCertFile": cert, "webKeyFile": ""}
		for k, v := range mode {
			body[k] = v
		}
		if err := saveSettings(t, settingsBody(t, body)); err != nil {
			t.Errorf("%v: a half pair the server does not read was refused: %v", mode, err)
		}
		off := map[string]string{}
		for k := range mode {
			off[k] = ""
		}
		if err := saveSettings(t, settingsBody(t, off)); err == nil {
			t.Errorf("%v: switching the mode off with a half pair stored was accepted", mode)
		}
	}
}
