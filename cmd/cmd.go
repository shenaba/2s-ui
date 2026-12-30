package cmd

import (
	"flag"
	"fmt"
	"os"
	"runtime/debug"

	"github.com/shenaba/2s-ui/cmd/migration"
	"github.com/shenaba/2s-ui/config"
	"github.com/shenaba/2s-ui/service/openvpn"
)

func ParseCmd() {
	var showVersion bool
	flag.BoolVar(&showVersion, "v", false, "show version")

	adminCmd := flag.NewFlagSet("admin", flag.ExitOnError)
	settingCmd := flag.NewFlagSet("setting", flag.ExitOnError)
	backupCmd := flag.NewFlagSet("backup", flag.ExitOnError)

	var username string
	var password string
	var port int
	var path string
	var subPort int
	var subPath string
	var certFile string
	var keyFile string
	var clearCert bool
	var reset bool
	var assumeYes bool
	var show bool
	var disableTwoFa bool
	var unlockLogin bool
	var output string
	var exclude string
	backupCmd.StringVar(&output, "output", "", "backup output file path (use - for stdout)")
	backupCmd.StringVar(&exclude, "exclude", "", "comma-separated tables to exclude: changes,stats")
	settingCmd.BoolVar(&reset, "reset", false, "reset all settings")
	settingCmd.BoolVar(&assumeYes, "yes", false, "skip the confirmation prompt for -reset")
	settingCmd.BoolVar(&show, "show", false, "show current settings")
	settingCmd.IntVar(&port, "port", 0, "set panel port")
	settingCmd.StringVar(&path, "path", "", "set panel path")
	settingCmd.StringVar(&certFile, "certFile", "", "set panel certificate file path (checked against the key)")
	settingCmd.StringVar(&keyFile, "keyFile", "", "set panel private key file path (checked against the certificate)")
	settingCmd.BoolVar(&clearCert, "clearCert", false, "clear the panel certificate and key paths, to serve HTTP after a restart")
	settingCmd.IntVar(&subPort, "subPort", 0, "set sub port")
	settingCmd.StringVar(&subPath, "subPath", "", "set sub path")

	adminCmd.BoolVar(&show, "show", false, "show first admin credentials")
	adminCmd.BoolVar(&reset, "reset", false, "reset first admin credentials")
	adminCmd.BoolVar(&assumeYes, "yes", false, "skip the confirmation prompt for -reset")
	adminCmd.StringVar(&username, "username", "", "set login username")
	adminCmd.StringVar(&password, "password", "", "set login password")
	adminCmd.BoolVar(&disableTwoFa, "disable-2fa", false, "turn off two-factor authentication (recovery for a lost authenticator)")
	adminCmd.BoolVar(&unlockLogin, "unlock", false, "clear login rate-limit counts and bans")

	oldUsage := flag.Usage
	flag.Usage = func() {
		oldUsage()
		fmt.Println()
		fmt.Println("Commands:")
		fmt.Println("    admin          set/reset/show first admin credentials")
		fmt.Println("    uri            Show panel URI")
		fmt.Println("    migrate        migrate form older version")
		fmt.Println("    setting        set/reset/show settings")
		fmt.Println("    backup         create a database backup")
		fmt.Println("    healthcheck    exit 0 while the panel is accepting connections")
		fmt.Println()
		adminCmd.Usage()
		fmt.Println()
		settingCmd.Usage()
		fmt.Println()
		backupCmd.Usage()
	}

	flag.Parse()
	if showVersion {
		fmt.Println("S-UI Panel\t", config.GetVersion())
		info, ok := debug.ReadBuildInfo()
		if ok {
			for _, dep := range info.Deps {
				if dep.Path == "github.com/sagernet/sing-box" {
					fmt.Println("Sing-Box\t", dep.Version)
					break
				}
			}
		}
		return
	}

	switch os.Args[1] {
	case "admin":
		err := adminCmd.Parse(os.Args[2:])
		if err != nil {
			fmt.Println(err)
			return
		}
		switch {
		case show:
			showAdmin()
		case reset:
			resetAdmin(assumeYes)
		case disableTwoFa:
			disableAdminTwoFa()
		case unlockLogin:
			unlockAdminLogin()
		default:
			updateAdmin(username, password)
			showAdmin()
		}

	case "uri":
		getPanelURI()

	case "healthcheck":
		healthCheck()

	case "migrate":
		if err := migration.MigrateDb(); err != nil {
			fmt.Println("Migration failed:", err)
			os.Exit(1)
		}

	case "setting":
		err := settingCmd.Parse(os.Args[2:])
		if err != nil {
			fmt.Println(err)
			return
		}
		switch {
		case show:
			showSetting()
		case reset:
			resetSetting(assumeYes)
		default:
			ok := updateSetting(port, path, certFile, keyFile, clearCert, subPort, subPath)
			showSetting()
			if !ok {
				os.Exit(1)
			}
		}

	case "backup":
		err := backupCmd.Parse(os.Args[2:])
		if err != nil {
			fmt.Println(err)
			return
		}
		backupDb(output, exclude)
	case "openvpn-hook":
		// Not a user-facing command: server.conf's client-connect/-disconnect
		// scripts exec `sui openvpn-hook connect|disconnect <tag>` and judge
		// the handshake by the exit code. Runs on every client connect, so it
		// stays quiet and fast (service/openvpn/hook.go).
		openvpn.RunHook(os.Args[2:])
	default:
		fmt.Println("Invalid subcommands")
		flag.Usage()
	}
}

// selfCommand is how to run this binary again, for the hints the CLI prints.
// Not "s-ui": that is the management script, which has no admin or setting
// subcommand, and the binary itself is not on PATH (/usr/local/s-ui/sui on a
// scripted install, elsewhere in Docker or on Windows).
func selfCommand() string {
	if len(os.Args) > 0 && os.Args[0] != "" {
		return os.Args[0]
	}
	return "sui"
}
