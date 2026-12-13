package database

import (
	"path/filepath"
	"testing"

	"github.com/shenaba/2s-ui/database/model"
)

func TestMigrateClientInboundOrder(t *testing.T) {
	path := filepath.Join(t.TempDir(), "order.db")
	if err := InitDB(path); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = CloseDBForTest() })
	// Simulate an upgrade from a panel that did not store priorities.
	if err := db.Where("key = ?", MigratedClientOrderKey).Delete(&model.Setting{}).Error; err != nil {
		t.Fatal(err)
	}
	cases := []struct{ name, before, after string }{
		{"lexical", `[1,10,2]`, `[1,2,10]`},
		{"duplicates and missing IDs", `[9,4,4,27]`, `[4,4,9,27]`},
		{"already sorted", `[1, 2, 10]`, `[1, 2, 10]`},
		{"empty", `[]`, `[]`},
		{"null", `null`, `null`},
		{"null ID", `[2,null,1]`, `[2,null,1]`},
		{"malformed", `[2,1`, `[2,1`},
	}
	const links = `[{"type":"external","uri":"https://example.org/"}]`
	for _, tc := range cases {
		c := model.Client{Name: tc.name, Inbounds: []byte(tc.before), Links: []byte(links)}
		if err := db.Create(&c).Error; err != nil {
			t.Fatal(err)
		}
	}
	restart := func() {
		t.Helper()
		if err := CloseDBForTest(); err != nil {
			t.Fatal(err)
		}
		if err := InitDB(path); err != nil {
			t.Fatal(err)
		}
	}
	check := func() {
		t.Helper()
		for _, tc := range cases {
			var c model.Client
			if err := db.Where("name = ?", tc.name).First(&c).Error; err != nil {
				t.Fatal(err)
			}
			if string(c.Inbounds) != tc.after || string(c.Links) != links {
				t.Errorf("%s: got inbounds %s, want %s and unchanged links, got %s", tc.name, c.Inbounds, tc.after, c.Links)
			}
		}
	}
	restart()
	check()
	// Even an order identical to the old editor's is now intentional.
	cases[0].after = cases[0].before
	if err := db.Model(&model.Client{}).Where("name = ?", cases[0].name).UpdateColumn("inbounds", []byte(cases[0].after)).Error; err != nil {
		t.Fatal(err)
	}
	restart()
	check()
}
