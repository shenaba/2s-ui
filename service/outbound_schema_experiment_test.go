package service

import (
	"encoding/json"
	"testing"

	"github.com/shenaba/2s-ui/core"
)

func TestOutboundSchema(t *testing.T) {
	old := corePtr
	corePtr = core.NewCore()
	t.Cleanup(func() { corePtr = old })

	data, err := (&OutboundService{}).Schema()
	if err != nil {
		t.Fatal(err)
	}
	var root struct {
		Ref  string `json:"$ref"`
		Defs map[string]struct {
			OneOf []json.RawMessage `json:"oneOf"`
		} `json:"$defs"`
	}
	if err := json.Unmarshal(data, &root); err != nil {
		t.Fatal(err)
	}
	if root.Ref != "#/$defs/Outbound" || len(root.Defs["Outbound"].OneOf) == 0 {
		t.Fatal("invalid outbound schema")
	}
}
