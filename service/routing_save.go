package service

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"sync"
	"time"

	"github.com/shenaba/2s-ui/core"
	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"

	"gorm.io/gorm"
)

// A generation prepared against one base must never replace a newer one
// between its commit and publication. Other writers can continue while a
// remote rule set downloads. Their effects are checked in the final transaction.
var routingSaveMu sync.Mutex

func isRoutingObject(obj string) bool {
	return obj == "rules" || obj == "dnsrules" || obj == "dnsservers"
}

func runtimeBase(db *gorm.DB) (string, error) {
	base, err := readBaseConfig(db)
	if err != nil {
		return "", err
	}
	migrated, err := routingMigrated(db)
	if err != nil || !migrated {
		return base, err
	}
	lists, err := loadRoutingLists(db)
	if err != nil {
		return "", err
	}
	var cfg SingBoxConfig
	if err = json.Unmarshal([]byte(base), &cfg); err != nil {
		return "", err
	}
	if err = lists.apply(&cfg); err != nil {
		return "", err
	}
	raw, err := json.Marshal(cfg)
	return string(raw), err
}

// A change outside the replaceable sections still needs a fresh box.
// Decode numbers without rounding them (routing marks and timeouts).
func onlyRoutingChanged(before, after []byte) bool {
	rest := func(raw []byte) map[string]any {
		var cfg map[string]any
		dec := json.NewDecoder(bytes.NewReader(raw))
		dec.UseNumber()
		if dec.Decode(&cfg) != nil {
			return nil
		}
		delete(cfg, "dns")
		if r, ok := cfg["route"].(map[string]any); ok {
			delete(r, "rules")
			delete(r, "rule_set")
			if len(r) == 0 {
				cfg["route"] = nil
			}
		}
		return cfg
	}
	a, b := rest(before), rest(after)
	return a != nil && b != nil && reflect.DeepEqual(a, b)
}

type routingWrite struct {
	obj, act, stamp string
	data            json.RawMessage
}

func (w routingWrite) write(tx *gorm.DB) error {
	if w.stamp != "" {
		base, err := readBaseConfig(tx)
		if err != nil {
			return err
		}
		if ConfigStamp(base) != w.stamp {
			return ErrConfigChanged
		}
	}
	switch w.obj {
	case "config":
		if err := checkBaseConfigLists(w.data); err != nil {
			return err
		}
		if err := checkRuleSetDownloads(w.data); err != nil {
			return err
		}
		if err := (&ConfigService{}).validateBaseConfig(w.data); err != nil {
			return err
		}
		return (&SettingService{}).SaveConfig(tx, w.data)
	case "rules":
		if w.act == "import" {
			if err := (&RouteRuleService{}).Import(tx, w.data); err != nil {
				return err
			}
			base, err := readBaseConfig(tx)
			if err != nil {
				return err
			}
			return checkRuleSetDownloads([]byte(base))
		}
		return routeRuleTable.Save(tx, w.act, w.data)
	case "dnsrules":
		return dnsRuleTable.Save(tx, w.act, w.data)
	case "dnsservers":
		return (&DnsServerService{}).Save(tx, w.act, w.data)
	}
	return fmt.Errorf("unknown routing object %q", w.obj)
}

type routingPlan struct {
	before, after []byte
	lists         *routingLists
}

// A short rollback-only transaction gives validation the exact same write
// semantics as the commit, including stamp checks, generated IDs and imports.
// The costly build and any network I/O run without a SQLite writer lock.
func (w routingWrite) stage(tx *gorm.DB) (*routingPlan, error) {
	base, err := runtimeBase(tx)
	if err != nil {
		return nil, err
	}
	before, err := validationConfig(tx, base)
	if err != nil {
		return nil, err
	}
	if err = w.write(tx); err != nil {
		return nil, err
	}
	next, err := runtimeBase(tx)
	if err != nil {
		return nil, err
	}
	if err = checkRemovedReferences(tx, base, []byte(next)); err != nil {
		return nil, err
	}
	after, err := validationConfig(tx, next)
	if err != nil {
		return nil, err
	}
	lists, err := loadRoutingLists(tx)
	if err != nil {
		return nil, err
	}
	return &routingPlan{before, after, lists}, nil
}

func (w routingWrite) preview(db *gorm.DB) (*routingPlan, error) {
	tx := db.Begin()
	if tx.Error != nil {
		return nil, tx.Error
	}
	defer tx.Rollback()
	return w.stage(tx)
}

func (s *ConfigService) saveRouting(w routingWrite, actor string) (*SaveResult, error) {
	routingSaveMu.Lock()
	defer routingSaveMu.Unlock()
	db := database.GetDB()
	planned, err := w.preview(db)
	if err != nil {
		return nil, err
	}
	changed := !bytes.Equal(planned.before, planned.after)
	if changed {
		if fault := corePtr.CheckConfig(planned.after); fault != nil {
			if added := core.NewConfigError(corePtr.CheckConfig(planned.before), fault); added != nil {
				return nil, fmt.Errorf("invalid config: %w", planned.lists.nameRules(added))
			}
		}
	}
	var prepared *core.PreparedRouting
	box := corePtr.GetInstance()
	restart := changed
	if changed && box != nil && corePtr.IsRunning() {
		// CheckConfig never downloads remote rule sets. Try starting the
		// routing before committing even when other options require a restart.
		prepared, err = corePtr.PrepareRouting(planned.after)
		if err != nil && !errors.Is(err, core.ErrRestartNeeded) {
			return nil, planned.lists.nameRules(err)
		}
		if prepared != nil && (restartQueued.Load() || !onlyRoutingChanged(planned.before, planned.after)) {
			prepared.Discard()
			prepared = nil
		}
		if prepared != nil {
			restart = false
			defer func() {
				if prepared != nil {
					prepared.Discard()
				}
			}()
		}
	}
	if restart {
		interruptCoreStart()
	}
	HoldCore(func() {
		dt := time.Now().Unix()
		err = db.Transaction(func(tx *gorm.DB) error {
			if database.GetDB() != db || (prepared != nil && box != corePtr.GetInstance()) {
				return ErrConfigChanged
			}
			actual, err := w.stage(tx)
			if err != nil {
				return err
			}
			if !bytes.Equal(planned.before, actual.before) || !bytes.Equal(planned.after, actual.after) {
				return ErrConfigChanged
			}
			if changed {
				if err = checkBaseRuleActions(tx, actual.before, actual.after); err != nil {
					return err
				}
			}
			return writeChanges(tx, model.Changes{DateTime: dt, Actor: actor, Key: w.obj, Action: w.act, Obj: w.data})
		})
		if err == nil {
			if prepared != nil {
				restart = !prepared.Apply()
				prepared = nil
			}
			SetLastUpdate(dt)
		}
	})
	if err != nil {
		return nil, err
	}
	if restart {
		s.requestRestart()
	} else if !corePtr.IsRunning() {
		s.StartCore()
	}
	return &SaveResult{Object: w.obj, Action: w.act}, nil
}
