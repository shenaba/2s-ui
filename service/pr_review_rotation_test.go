package service

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/database/model"
)

func TestReviewVLESSRotationPreservesListener(t *testing.T) {
	s := runningPanel(t)
	db := database.GetDB()
	if err := save(t, s, "inbounds", "new", `{"type":"vless","tag":"review-vless","listen":"127.0.0.1","listen_port":0}`); err != nil {
		t.Fatal(err)
	}
	var in model.Inbound
	if e := db.Where("tag = ?", "review-vless").First(&in).Error; e != nil {
		t.Fatal(e)
	}
	for i, name := range []string{"one", "two"} {
		seedClient(t, &model.Client{Name: name, Enable: true, Inbounds: json.RawMessage(fmt.Sprintf("[%d]", in.Id)), Config: json.RawMessage(fmt.Sprintf(`{"vless":{"name":"%s","uuid":"8b5e6d3c-3f3e-4c1a-9b1e-2b8a4f6f0a1%d"}}`, name, i))})
	}
	update := func() {
		t.Helper()
		if e := s.InboundService.UpdateInboundsUsers(db, []uint{in.Id}); e != nil {
			t.Fatal(e)
		}
	}
	update()
	box := corePtr.GetInstance()
	prev, ok := box.Inbound().Get(in.Tag)
	if !ok {
		t.Fatal("no initial listener")
	}
	if e := db.Model(&model.Client{}).Where("name = ?", "one").UpdateColumn("config", `{"vless":{"name":"one","uuid":"8b5e6d3c-3f3e-4c1a-9b1e-2b8a4f6f0a12"}}`).Error; e != nil {
		t.Fatal(e)
	}
	update()
	if next, ok := box.Inbound().Get(in.Tag); !ok || prev != next {
		t.Errorf("rotating the first of two users replaced the VLESS listener")
	}
}
