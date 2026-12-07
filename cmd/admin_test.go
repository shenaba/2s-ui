package cmd

import (
	"os"
	"testing"

	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/service"
)

// The CLI never initialises the logger, so a password check that logged from
// inside the service would panic on a nil logger: `s-ui admin -reset -yes`
// sets "admin", which is weak.
func TestAdminCommandsWithWeakPasswordsDoNotPanic(t *testing.T) {
	t.Setenv("SUI_DB_FOLDER", t.TempDir())
	t.Cleanup(func() { _ = database.CloseDBForTest() })
	resetAdmin(true)
	updateAdmin("someone", "weak")
	user, err := (&service.UserService{}).GetFirstUser()
	if err != nil {
		t.Fatal(err)
	}
	if user.Username != "someone" {
		t.Fatalf("username = %q, want %q", user.Username, "someone")
	}
}

// Without a terminal there is nowhere to read a password without echoing it,
// so the interactive reset must refuse instead of reading a visible line.
// A pipe, not the test's own stdin: run from a shell that may be a terminal.
func TestReadNewPasswordRefusesWithoutATerminal(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if _, err := w.WriteString("secret\nsecret\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := readNewPasswordFrom(int(r.Fd())); err != errNoTerminal {
		t.Fatalf("err = %v, want errNoTerminal", err)
	}
}
