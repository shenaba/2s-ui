package service

import (
	"strconv"
	"testing"

	"github.com/shenaba/2s-ui/database/model"
)

// The identity belongs to the row. A create gets a fresh one even when the
// request carries one (a clone posts its source's); an edit keeps the stored
// one whatever the request says; the list a master reads reports it.
func TestInboundSaveOwnsPanelUid(t *testing.T) {
	db := saveDetourDB(t)
	stored := func(tag string) string {
		t.Helper()
		var row model.Inbound
		if err := db.Where("tag = ?", tag).First(&row).Error; err != nil {
			t.Fatal(err)
		}
		return row.PanelUid
	}
	if err := saveInbound(db, "new", `{"type":"mixed","tag":"a","listen":"127.0.0.1","listen_port":0,"panel_uid":"copied"}`); err != nil {
		t.Fatal(err)
	}
	if err := saveInbound(db, "new", `{"type":"mixed","tag":"b","listen":"127.0.0.1","listen_port":0,"panel_uid":"copied"}`); err != nil {
		t.Fatal(err)
	}
	a, b := stored("a"), stored("b")
	if a == "" || a == "copied" || b == "" || b == "copied" || a == b {
		t.Fatalf("created identities a=%q b=%q: want fresh and distinct", a, b)
	}
	var row model.Inbound
	if err := db.Where("tag = ?", "a").First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if err := saveInbound(db, "edit", `{"id":`+strconv.FormatUint(uint64(row.Id), 10)+`,"type":"mixed","tag":"a2","listen":"127.0.0.1","listen_port":0,"panel_uid":"forged"}`); err != nil {
		t.Fatal(err)
	}
	if got := stored("a2"); got != a {
		t.Errorf("edit changed the identity: %q -> %q", a, got)
	}
}
