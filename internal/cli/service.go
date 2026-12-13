package cli

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/Saransh-Jainbu/nestnas/internal/service"
	"github.com/Saransh-Jainbu/nestnas/pkg/app"
)

// Service runs `nestnas service install|uninstall|status`: start NestNAS automatically.
func Service(args []string) {
	if len(args) == 0 {
		fatal(fmt.Errorf("usage: nestnas service install|uninstall|status"))
	}
	fs := flag.NewFlagSet("service", flag.ExitOnError)
	port := fs.Int("port", envInt("NESTNAS_PORT", 8080), "plain-HTTP port (this computer only)")
	tlsPort := fs.Int("tls-port", envInt("NESTNAS_TLS_PORT", 8443), "encrypted HTTPS port for other devices")
	setupPort := fs.Int("setup-port", envInt("NESTNAS_SETUP_PORT", 8081), "device-setup port (public certificate only)")
	home := fs.String("home", app.DefaultHome(), "NestNAS settings folder")
	_ = fs.Parse(args[1:])

	switch args[0] {
	case "install":
		exe, err := os.Executable()
		if err == nil {
			exe, err = filepath.EvalSymlinks(exe)
		}
		if err != nil {
			fatal(err)
		}
		notes, err := service.Install(service.Opts{Exe: exe, Port: *port, TLSPort: *tlsPort, SetupPort: *setupPort, Home: *home})
		if err != nil {
			fatal(err)
		}
		fmt.Printf("\n  NestNAS will now start automatically and is running in the background.\n  Open: http://localhost:%d\n\n", *port)
		for _, n := range notes {
			fmt.Println("  •", n)
		}
	case "uninstall":
		if err := service.Uninstall(); err != nil {
			fatal(err)
		}
		fmt.Println("Autostart removed. Your files and settings were not touched.")
	case "status":
		fmt.Println(service.Status())
	default:
		fatal(fmt.Errorf("unknown service command %q", args[0]))
	}
}
