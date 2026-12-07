package cmd

import (
	"errors"
	"fmt"
	"os"

	"github.com/shenaba/2s-ui/config"
	"github.com/shenaba/2s-ui/database"
	"github.com/shenaba/2s-ui/service"

	"golang.org/x/term"
)

// resetAdmin resets the first account to the username "admin".
//
// Interactively it confirms, then asks for the new password twice on the
// terminal without echoing it (upstream alireza0/s-ui#1366), so recovering
// access no longer means passing through admin/admin. Without a terminal it
// refuses rather than read a visible line. assumeYes comes from -yes and keeps
// the scripted behaviour, admin/admin, for a script that needs the default.
//
// The confirmation stays either way: a mistyped command used to turn a live
// panel into one with the best-known default credentials in the world.
func resetAdmin(assumeYes bool) {
	newPassword := "admin"
	if !assumeYes {
		if !term.IsTerminal(int(os.Stdin.Fd())) {
			fmt.Println(errNoTerminal)
			os.Exit(1)
		}
		fmt.Println("This resets the first admin account to the username \"admin\" with a new password.")
		if !confirm("Type y to continue: ") {
			fmt.Println("cancelled")
			return
		}
		password, err := readNewPassword()
		if err != nil {
			fmt.Println(err)
			os.Exit(1)
		}
		newPassword = password
	}

	err := database.InitDB(config.GetDBPath())
	if err != nil {
		fmt.Println(err)
		return
	}

	userService := service.UserService{}
	err = userService.UpdateFirstUser("admin", newPassword)
	if err != nil {
		fmt.Println("reset admin credentials failed:", err)
		return
	}
	if assumeYes {
		fmt.Println("reset admin credentials success: username \"admin\", password \"admin\"")
		fmt.Println("Anyone who can reach the panel can log in until you change them:")
		fmt.Println("  " + selfCommand() + " admin -reset   (asks for a new password)")
		return
	}
	fmt.Println("reset admin credentials success: username \"admin\" with the new password")
	warnWeakPassword(newPassword)
}

var errNoTerminal = errors.New("no terminal to read the new password from: run this in a terminal, use -username and -password, or -reset -yes for admin/admin")

// readNewPassword asks for a password twice on the terminal without echoing
// it, and takes it exactly as typed: leading and trailing spaces are part of a
// password. It reads the terminal itself rather than through a buffered reader
// on stdin, which could swallow the second line into the first read's buffer.
func readNewPassword() (string, error) {
	return readNewPasswordFrom(int(os.Stdin.Fd()))
}

func readNewPasswordFrom(fd int) (string, error) {
	if !term.IsTerminal(fd) {
		return "", errNoTerminal
	}
	fmt.Print("Enter new password: ")
	first, err := term.ReadPassword(fd)
	fmt.Println()
	if err != nil {
		return "", fmt.Errorf("error reading password: %w", err)
	}
	if len(first) == 0 {
		return "", errors.New("password cannot be empty")
	}
	fmt.Print("Confirm new password: ")
	second, err := term.ReadPassword(fd)
	fmt.Println()
	if err != nil {
		return "", fmt.Errorf("error reading password: %w", err)
	}
	if string(first) != string(second) {
		return "", errors.New("passwords do not match, nothing changed")
	}
	return string(first), nil
}

// warnWeakPassword prints, rather than logs, the strength warning: the CLI
// never initialises the logger, and a logger call here would panic.
func warnWeakPassword(password string) {
	if warning := service.PasswordStrengthWarning(password); warning != "" {
		fmt.Println("warning:", warning)
	}
}

// disableAdminTwoFa is the only way back in once the second factor cannot be
// satisfied -- a lost authenticator, or a clock that moved backwards past the
// replay high-water mark. The panel side of this asks for the password on
// purpose; here the password is not what is missing.
func disableAdminTwoFa() {
	err := database.InitDB(config.GetDBPath())
	if err != nil {
		fmt.Println(err)
		return
	}

	userService := service.UserService{}
	err = userService.ClearFirstUserTwoFa()
	if err != nil {
		fmt.Println("disable two-factor authentication failed:", err)
	} else {
		fmt.Println("two-factor authentication disabled")
	}
}

// unlockAdminLogin is the out-of-band recovery path for the login limiter.
// Exposing this through the panel would let an unauthenticated caller erase
// the protection it is meant to enforce; shell access already implies access
// to the database and is the same trust boundary as credential/2FA recovery.
func unlockAdminLogin() {
	err := database.InitDB(config.GetDBPath())
	if err != nil {
		fmt.Println(err)
		return
	}

	guard := service.LoginGuardService{}
	if err := guard.ClearAll(); err != nil {
		fmt.Println("clear login bans failed:", err)
	} else {
		fmt.Println("login rate-limit counts and bans cleared")
	}
}

func updateAdmin(username string, password string) {
	// Failures exit non-zero: install.sh sets the first admin through this
	// command and has to be able to tell that it did not take.
	err := database.InitDB(config.GetDBPath())
	if err != nil {
		fmt.Println(err)
		os.Exit(1)
	}

	if username != "" || password != "" {
		userService := service.UserService{}
		err := userService.UpdateFirstUser(username, password)
		if err != nil {
			fmt.Println("reset admin credentials failed:", err)
			os.Exit(1)
		}
		fmt.Println("reset admin credentials success")
		if password != "" {
			warnWeakPassword(password)
		}
	}
}

func showAdmin() {
	err := database.InitDB(config.GetDBPath())
	if err != nil {
		fmt.Println(err)
		return
	}
	userService := service.UserService{}
	userModel, err := userService.GetFirstUser()
	if err != nil {
		fmt.Println("get current user info failed,error info:", err)
	}
	username := userModel.Username
	userpasswd := userModel.Password
	if (username == "") || (userpasswd == "") {
		fmt.Println("current username or password is empty")
	}
	fmt.Println("First admin credentials:")
	fmt.Println("\tUsername:\t", username)
	fmt.Println("\tPassword:\t <hashed, not recoverable>")
	fmt.Println("To set a new password, run: " + selfCommand() + " admin -username <user> -password <pass>")
}
