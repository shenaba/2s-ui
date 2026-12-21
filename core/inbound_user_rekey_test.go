package core

import (
	"testing"

	"github.com/sagernet/sing-box/option"
)

func TestInboundUserRekeyed(t *testing.T) {
	current := []option.TUICUser{
		{Name: "first", UUID: "id-1", Password: "credential-1"},
		{Name: "second", UUID: "id-2", Password: "credential-2"},
	}
	for _, tc := range []struct {
		name string
		next []option.TUICUser
		want bool
	}{
		{"unchanged", current, false},
		{"reordered", []option.TUICUser{current[1], current[0]}, false},
		{"removed", current[1:], false},
		{"added", append(append([]option.TUICUser{}, current...), option.TUICUser{Name: "new"}), false},
		{"new password", []option.TUICUser{{Name: "first", UUID: "id-1", Password: "updated"}, current[1]}, true},
		{"new uuid", []option.TUICUser{{Name: "first", UUID: "updated", Password: "credential-1"}, current[1]}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := len(rekeyedUsers(current, tc.next, func(u option.TUICUser) string { return u.Name })) > 0; got != tc.want {
				t.Errorf("credential rotation=%v, want %v", got, tc.want)
			}
		})
	}
}
