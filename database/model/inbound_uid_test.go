package model

import (
	"encoding/json"
	"strings"
	"testing"
)

// panel_uid is panel shape only: read off a request or a node's snapshot,
// never left in Options (everything there is fed to sing-box), never in the
// sing-box shape, always in the full panel shape a master reads.
func TestInboundPanelUidStaysOutOfTheSingBoxShape(t *testing.T) {
	var in Inbound
	if err := json.Unmarshal([]byte(`{"type":"vless","tag":"a","listen_port":1,"panel_uid":"u-1","remote_uid":"forged"}`), &in); err != nil {
		t.Fatal(err)
	}
	if in.PanelUid != "u-1" {
		t.Errorf("PanelUid = %q, want u-1", in.PanelUid)
	}
	if in.RemoteUid != "" {
		t.Errorf("RemoteUid = %q: it is assigned by adoption, not by a caller", in.RemoteUid)
	}
	for _, key := range []string{"panel_uid", "remote_uid"} {
		if strings.Contains(string(in.Options), key) {
			t.Errorf("%s left in Options: %s", key, in.Options)
		}
	}
	singBox, err := json.Marshal(in)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(singBox), "panel_uid") {
		t.Errorf("panel_uid reached the sing-box shape: %s", singBox)
	}
	full, err := in.MarshalFull()
	if err != nil {
		t.Fatal(err)
	}
	if (*full)["panel_uid"] != "u-1" {
		t.Errorf("full shape panel_uid = %v, want u-1", (*full)["panel_uid"])
	}
}

func TestNewPanelUidIsFresh(t *testing.T) {
	a, err := NewPanelUid()
	if err != nil {
		t.Fatal(err)
	}
	b, err := NewPanelUid()
	if err != nil {
		t.Fatal(err)
	}
	if a == "" || a == b {
		t.Errorf("NewPanelUid gave %q and %q", a, b)
	}
}
