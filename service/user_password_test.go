package service

import "testing"

func TestPasswordStrengthWarning(t *testing.T) {
	for _, tc := range []struct {
		password string
		weak     bool
	}{
		{"", true},
		{"admin", true},
		{"short1A", true},
		{"alllowercase1", true},
		{"ALLUPPERCASE1", true},
		{"NoDigitsHere", true},
		{"Strong1Password", false},
		// Taken as typed: spaces count toward the length.
		{" Spaced 1Pass ", false},
		// Length is in characters, not bytes.
		{"Пароль1", true},
		{"Пароль1Я", false},
	} {
		if got := PasswordStrengthWarning(tc.password) != ""; got != tc.weak {
			t.Errorf("%q: weak=%v, want %v", tc.password, got, tc.weak)
		}
	}
}
