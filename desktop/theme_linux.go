//go:build linux

package main

import "os"

// The dashboard is dark only. On Linux the window's menu bar, header bar (GNOME) and dialogs
// are drawn by GTK and follow the desktop theme, so under a light theme they would be a bright
// strip above a dark page. Ask GTK for its dark variant for this app only. It must be set
// before GTK starts (wails.Run), and a theme the user chose explicitly is left alone.
// Title bars drawn by the window manager (e.g. KDE on X11) follow the system and are not affected.
func init() {
	if os.Getenv("GTK_THEME") == "" {
		_ = os.Setenv("GTK_THEME", "Adwaita:dark")
	}
}
