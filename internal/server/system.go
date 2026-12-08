package server

import (
	"net"
	"net/http"
	"os"

	"github.com/Saransh-Jainbu/nestnas/internal/config"
)

// ---------- system / connectivity ----------

func LANURLs(port int) []string { return LANURLsScheme("http", port) }

// LANURLsScheme lists the addresses other devices on the network can use.
func LANURLsScheme(scheme string, port int) []string {
	var out []string
	addrs, _ := net.InterfaceAddrs()
	for _, a := range addrs {
		ipn, ok := a.(*net.IPNet)
		if !ok || ipn.IP.IsLoopback() || ipn.IP.To4() == nil {
			continue
		}
		if ipn.IP.IsPrivate() || ipn.IP.IsGlobalUnicast() {
			out = append(out, scheme+"://"+net.JoinHostPort(ipn.IP.String(), itoa(port)))
		}
	}
	return out
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b [20]byte
	i := len(b)
	for ; n > 0; n /= 10 {
		i--
		b[i] = byte('0' + n%10)
	}
	return string(b[i:])
}

func (s *Server) system(w http.ResponseWriter, r *http.Request, u config.User) {
	storage := s.st.StoragePath()
	free, _ := diskFree(storage)
	total, _ := diskTotal(storage)
	var allotted int64
	for _, x := range s.st.Users() {
		allotted += x.QuotaBytes
	}
	hn, _ := os.Hostname()
	jsonOut(w, 200, map[string]interface{}{
		"version":      s.Version,
		"hostname":     hn,
		"urls":         s.deviceURLs(),
		"tls":          map[string]interface{}{"enabled": s.TLSPort > 0, "port": s.TLSPort, "fingerprint": s.caPrint, "setup_urls": s.setupURLs()},
		"encryption":   map[string]interface{}{"enabled": s.encrypted(), "locked": s.locked(), "auto_unlock": s.st.AutoUnlock(), "convert": s.conv.get(), "pending": s.st.Converting()},
		"storage_path": storage,
		"disk_free":    free,
		"disk_total":   total,
		"allotted":     allotted,
		"remote":       remoteStatus(),
		"trusted":      s.trustedStatus(),
	})
}

// deviceURLs are the addresses other devices should use: HTTPS when it is available.
func (s *Server) deviceURLs() []string {
	if s.TLSPort > 0 {
		urls := LANURLsScheme("https", s.TLSPort)
		if t := s.trustedURL(); t != "" {
			urls = append([]string{t}, urls...)
		}
		return urls
	}
	return LANURLs(s.Port)
}

// setupURLs are the plain-HTTP device-setup addresses (public certificate only).
func (s *Server) setupURLs() []string {
	if s.SetupPort <= 0 {
		return []string{}
	}
	return LANURLsScheme("http", s.SetupPort)
}
