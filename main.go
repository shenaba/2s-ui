package main

import (
	"log"
	"os"
	"os/signal"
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
	for sig := range sigCh {
		switch sig {
		case syscall.SIGHUP:
			if err := database.RestartWithImportRecovery(panel.RestartApp, panel.Start, panel.Stop); err != nil {
				panel.Stop()
				log.Fatal("restart failed: ", err)
			}
		default:
			panel.Stop()
			return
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
