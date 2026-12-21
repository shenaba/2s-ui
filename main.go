package main

import (
	"log"
	"os"
	"os/signal"
	"runtime"
	"syscall"
	_ "time/tzdata"

	"github.com/shenaba/2s-ui/app"
	"github.com/shenaba/2s-ui/cmd"
	"github.com/shenaba/2s-ui/database"
)

func runApp() {
	if err := database.RecoverInterruptedImport(); err != nil {
		log.Fatal(err)
	}
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGHUP, syscall.SIGTERM)
	defer signal.Stop(sigCh)

	panel := app.NewApp()
	initialized := false
	start := func() error {
		if err := panel.Init(); err != nil {
			return err
		}
		initialized = true
		return panel.Start()
	}
	stop := func() {
		if initialized {
			panel.Stop()
		}
	}
	reset := func() { panel = app.NewApp(); initialized = false }
	if err := database.StartWithImportRecovery(start, stop, reset); err != nil {
		log.Fatal(err)
	}
	for {
		select {
		case <-database.RestoreReady():
			if err := database.ActivateImport(panel.StopForRestore, restartAfterRestore); err != nil {
				log.Printf("database restore failed: %v", err)
				if database.PendingImport() {
					log.Fatal("database rollback incomplete")
				}
				if err := panel.Start(); err != nil {
					log.Fatal(err)
				}
			}
		case sig := <-sigCh:
			if sig != syscall.SIGHUP {
				panel.Stop()
				return
			}
			if err := database.RestartUnlessRestoring(panel.RestartApp); err != nil {
				panel.Stop()
				log.Fatal("restart failed: ", err)
			}
		}
	}
}

func main() {
	if len(os.Args) < 2 {
		runApp()
		return
	} else {
		cmd.ParseCmd()
	}
}

// Same executable, arguments, working directory and PID on Unix. This also
// retires in-memory sessions on restores that retain the old password hash.
func restartAfterRestore() error {
	if runtime.GOOS == "windows" {
		// The Windows supervisor restarts the panel after an import.
		p, err := os.FindProcess(os.Getpid())
		if err != nil {
			return err
		}
		return p.Kill()
	}
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	return syscall.Exec(exe, os.Args, os.Environ())
}
