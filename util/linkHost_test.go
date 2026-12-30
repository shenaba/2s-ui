package util

import (
	"encoding/json"
	"testing"

	"github.com/shenaba/2s-ui/database/model"
)

// The snapshot outlives the request that produced it, so a loopback host must
// never be written: every subscription built from it would point at the client
// itself. An unusable host keeps the previous value when that one is good, and
// fails the save (naming the fix) when there is nothing to keep.
func TestFillOutJsonRefusesUnusableHosts(t *testing.T) {
	unusable := []string{"127.0.0.1", "::1", "[::1]", "::ffff:127.0.0.1", "localhost", "localhost.", "local.localhost", "127.0.0.1.", "user@example.com", "0.0.0.0", "::", ""}
	for _, host := range unusable {
		t.Run("fresh/"+host, func(t *testing.T) {
			inbound := &model.Inbound{
				Type: "vless", Tag: "vl-in",
				Options: json.RawMessage(`{"listen_port":443}`),
				OutJson: json.RawMessage(`{}`),
			}
			err := FillOutJson(inbound, host)
			if err == nil {
				t.Fatalf("FillOutJson(%q) = nil, want an error", host)
			}
		})
	}

	t.Run("keeps the previous address", func(t *testing.T) {
		inbound := &model.Inbound{
			Type: "vless", Tag: "vl-in",
			Options: json.RawMessage(`{"listen_port":443}`),
			OutJson: json.RawMessage(`{"server":"panel.example.com","server_port":443}`),
		}
		if err := FillOutJson(inbound, "127.0.0.1"); err != nil {
			t.Fatal(err)
		}
		var out map[string]interface{}
		if err := json.Unmarshal(inbound.OutJson, &out); err != nil {
			t.Fatal(err)
		}
		if out["server"] != "panel.example.com" {
			t.Errorf("server = %v, want the stored address", out["server"])
		}
	})
}
