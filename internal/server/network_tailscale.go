package server

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// ---------- remote access (Tailscale) ----------

type remoteInfo struct {
	Installed bool   `json:"installed"`
	Connected bool   `json:"connected"`
	IP        string `json:"ip"`
	Hint      string `json:"hint"`
}

func run(timeout time.Duration, name string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, name, args...).Output()
	return strings.TrimSpace(string(out)), err
}

// remoteStatus reports whether Tailscale is installed and signed in on this computer.
func remoteStatus() remoteInfo {
	ri := remoteInfo{Hint: "curl -fsSL https://tailscale.com/install.sh | sh && sudo tailscale up"}
	if _, err := exec.LookPath("tailscale"); err != nil {
		return ri
	}
	ri.Installed = true
	if ip, err := run(3*time.Second, "tailscale", "ip", "-4"); err == nil && ip != "" {
		ri.Connected, ri.IP = true, strings.Fields(ip)[0]
	} else {
		ri.Hint = "sudo tailscale up"
	}
	return ri
}
