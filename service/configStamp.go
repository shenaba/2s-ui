package service

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"

	"github.com/shenaba/2s-ui/database/model"

	"gorm.io/gorm"
)

// ConfigStamp identifies the content of a stored base config. Every payload
// that carries the config carries its stamp, and the SPA sends it back on a
// config save, so a page that went stale -- left open across a restore, or in
// another tab -- cannot write its old config over a newer one (upstream #1374).
//
// It is a content hash rather than the change counter on purpose: a save that
// leaves the config as it was, or a restore of the same config, does not make
// an open page stale.
func ConfigStamp(config string) string {
	sum := sha256.Sum256([]byte(config))
	return hex.EncodeToString(sum[:8])
}

// ErrConfigChanged refuses a config save made from a config that is no longer
// the stored one.
var ErrConfigChanged = errors.New("the config was changed since this page loaded it: reload the page and make the change again")

// checkConfigBase returns ErrConfigChanged unless base stamps the config
// stored in tx. An empty base skips the check, for callers that predate it
// (apiv2 scripts, the Telegram bot, an older SPA).
func (s *SettingService) checkConfigBase(tx *gorm.DB, base string) error {
	if base == "" {
		return nil
	}
	var stored model.Setting
	if err := tx.Where("key = ?", "config").Limit(1).Find(&stored).Error; err != nil {
		return err
	}
	// The same fallback getString gives the read side: a panel that never
	// saved its config serves the default, and stamps that.
	current := stored.Value
	if stored.Id == 0 {
		current = defaultValueMap["config"]
	}
	if ConfigStamp(current) != base {
		return ErrConfigChanged
	}
	return nil
}
