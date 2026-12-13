// Package cli is the code behind the nestnas command line; main.go picks the command.
package cli

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"syscall"

	"github.com/Saransh-Jainbu/nestnas/internal/config"
	"github.com/Saransh-Jainbu/nestnas/pkg/app"
)

// restarting is set while an update restarts the program, so Serve doesn't return first.
var restarting int32

// Serve runs `nestnas serve` until it is stopped. version is what Settings compares
// with the newest release.
func Serve(args []string, version string) {
	fs := flag.NewFlagSet("serve", flag.ExitOnError)
	port := fs.Int("port", envInt("NESTNAS_PORT", 8080), "plain-HTTP port (this computer only)")
	tlsPort := fs.Int("tls-port", envInt("NESTNAS_TLS_PORT", 8443), "encrypted HTTPS port for other devices (-1 to disable)")
	setupPort := fs.Int("setup-port", envInt("NESTNAS_SETUP_PORT", 8081), "plain-HTTP port serving ONLY the public certificate for new devices (-1 to disable)")
	home := fs.String("home", app.DefaultHome(), "where NestNAS keeps its settings")
	addr := fs.String("listen", "0.0.0.0", "address the HTTPS port listens on (127.0.0.1 = this machine only)")
	_ = fs.Parse(args)

	in, err := app.Start(app.Options{Home: *home, Port: *port, TLSPort: *tlsPort, SetupPort: *setupPort, Listen: *addr, Version: version})
	if err != nil {
		if errors.Is(err, config.ErrLocked) {
			fmt.Fprintln(os.Stderr, "NestNAS is already running with these settings.")
			os.Exit(1)
		}
		fatal(err)
	}
	if exe, err := os.Executable(); err == nil {
		if real, err := filepath.EvalSymlinks(exe); err == nil {
			exe = real
		}
		// Settings can install a new release in place of this file, then restart into it.
		in.EnableSelfUpdate(exe, func() {
			atomic.StoreInt32(&restarting, 1)
			fmt.Println("\n  Restarting into the new version...")
			_ = in.Close()
			if err := restartSelf(exe); err != nil { //nolint:staticcheck // on Windows it only returns on failure
				fatal(fmt.Errorf("restart after update failed: %v (start NestNAS again)", err))
			}
		})
	}
	fmt.Println("\n  NestNAS is running!")
	if !in.Configured() {
		fmt.Println("  First time? Open the link below to finish setup.")
	}
	fmt.Printf("\n  On this laptop:                  http://localhost:%d\n", *port)
	if in.TLSPort > 0 {
		for _, u := range app.DeviceURLs(in.TLSPort) {
			fmt.Printf("  From other devices (encrypted):  %s\n", u)
		}
		fmt.Printf("\n  Encrypted with TLS 1.3. A new phone/computer must install the NestNAS certificate once.\n")
		if in.SetupPort > 0 {
			for _, u := range app.SetupURLs(in.SetupPort) {
				fmt.Printf("  Easiest: open this on the new device:  %s\n", u)
			}
		}
		fmt.Printf("  Certificate fingerprint:\n  %s\n", in.CAPrint)
	}
	fmt.Println("\n  (Ctrl+C to stop)")

	go func() {
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, os.Interrupt, syscall.SIGTERM)
		<-sig
		fmt.Println("\nBye!")
		_ = in.Close()
	}()
	err = in.Wait()
	if atomic.LoadInt32(&restarting) == 1 {
		select {} // the update's restart replaces or ends this process
	}
	if err != nil {
		fatal(err)
	}
}

func envInt(k string, d int) int {
	if v, err := strconv.Atoi(os.Getenv(k)); err == nil {
		return v
	}
	return d
}

func fatal(err error) {
	fmt.Fprintln(os.Stderr, "error:", err)
	os.Exit(1)
}
