package server

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Saransh-Jainbu/nestnas/internal/acme/acmetest"
	"github.com/Saransh-Jainbu/nestnas/internal/config"
	"github.com/Saransh-Jainbu/nestnas/internal/duckdns"
)

// fakeDuck is DuckDNS for one name, "myhome", with token "tok-1234-5678".
type fakeDuck struct {
	mu           sync.Mutex
	ip, ip6, txt string
	txtSets      int
}

func (f *fakeDuck) get() (ip, ip6, txt string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ip, f.ip6, f.txt
}

func (f *fakeDuck) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	q := r.URL.Query()
	if q.Get("token") != "tok-1234-5678" || q.Get("domains") != "myhome" {
		w.Write([]byte("KO"))
		return
	}
	switch {
	case q.Get("txt") != "" && q.Get("clear") == "true":
		f.txt = ""
	case q.Get("txt") != "":
		f.txt = q.Get("txt")
		f.txtSets++
	case q.Get("clear") == "true":
		f.ip, f.ip6 = "", ""
	case q.Get("ip") != "":
		f.ip = q.Get("ip")
	}
	if q.Get("txt") != "" {
		w.Write([]byte("OK\n" + f.txt + "\nUPDATED"))
		return
	}
	w.Write([]byte("OK\n" + f.ip + "\n" + f.ip6 + "\nUPDATED"))
}

func call(s *Server, h func(http.ResponseWriter, *http.Request, config.User), method, body string) (int, map[string]interface{}) {
	r := httptest.NewRequest(method, "/api/trusted", strings.NewReader(body))
	w := httptest.NewRecorder()
	h(w, r, config.User{Name: "admin", Admin: true})
	var out map[string]interface{}
	json.Unmarshal(w.Body.Bytes(), &out)
	return w.Code, out
}

func TestTrustedAddress(t *testing.T) {
	duck := &fakeDuck{ip: "203.0.113.9", ip6: "2001:db8::1"}
	dsrv := httptest.NewServer(duck)
	defer dsrv.Close()
	ca := acmetest.New(t, func(fqdn string) string {
		if fqdn != "_acme-challenge.myhome.duckdns.org" {
			return ""
		}
		_, _, txt := duck.get()
		return txt
	})
	t.Setenv("NESTNAS_DUCKDNS_API", dsrv.URL)
	t.Setenv("NESTNAS_ACME_DIR", ca.Dir())
	oldNS, oldIP := duckdns.LookupNS, lanIPFn
	duckdns.LookupNS = func(context.Context) []string { return nil }
	acmePoll = time.Millisecond
	lanIPFn = func() string { return "192.168.1.5" }
	defer func() { duckdns.LookupNS, lanIPFn, acmePoll = oldNS, oldIP, 0 }()

	s := newTestServer(t, t.TempDir())
	s.home = t.TempDir()
	s.TLSPort = 8443
	s.trust.started, s.trust.wake = true, make(chan struct{}, 1) // no background loop: tick by hand

	if c, out := call(s, s.trustedAPI, "POST", `{"name":"myhome","token":"wrong-token"}`); c != 400 || !strings.Contains(out["error"].(string), "token") {
		t.Fatalf("a wrong token must be refused: %d %v", c, out)
	}
	if c, _ := call(s, s.trustedAPI, "POST", `{"name":"someone-else.duckdns.org","token":"tok-1234-5678"}`); c != 400 {
		t.Fatal("a name outside the account must be refused")
	}
	if c, _ := call(s, s.trustedAPI, "POST", `{"name":"home.example.com","token":"tok-1234-5678"}`); c != 400 {
		t.Fatal("a name that is not a DuckDNS name must be refused")
	}
	if c, out := call(s, s.trustedAPI, "POST", `{"name":"MyHome.duckdns.org.","token":"tok-1234-5678"}`); c != 200 || out["name"] != "myhome.duckdns.org" {
		t.Fatalf("turning on failed: %d %v", c, out)
	}
	if fi, err := os.Stat(filepath.Join(s.home, "trusted", "settings.json")); err != nil || (fi.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/') {
		t.Fatalf("the token file must be private: %v %v", err, fi)
	}

	s.trustedTick()
	_, st := call(s, s.trustedAPI, "GET", "")
	if st["on"] != true || st["url"] != "https://myhome.duckdns.org:8443" || st["message"] != "" {
		t.Fatalf("status after setup: %v", st)
	}
	if ip, ip6, txt := duck.get(); ip != "192.168.1.5" || ip6 != "" || txt != "" {
		t.Errorf("DuckDNS after setup: ip %q ip6 %q txt %q (want the home address, no IPv6, check record removed)", ip, ip6, txt)
	}
	if c := s.TrustedCertificate(&tls.ClientHelloInfo{ServerName: "myhome.duckdns.org"}); c == nil || c.Leaf.DNSNames[0] != "myhome.duckdns.org" {
		t.Error("the trusted name must get the Let's Encrypt certificate")
	}
	for _, n := range []string{"", "192.168.1.5", "other.duckdns.org"} {
		if s.TrustedCertificate(&tls.ClientHelloInfo{ServerName: n}) != nil {
			t.Errorf("%q must keep the NestNAS certificate", n)
		}
	}
	if u := s.deviceURLs(); len(u) == 0 || u[0] != "https://myhome.duckdns.org:8443" {
		t.Errorf("phones should be offered the trusted address first: %v", u)
	}

	// A restart loads the saved certificate.
	s2 := newTestServer(t, t.TempDir())
	s2.home, s2.TLSPort = s.home, 8443
	s2.EnableTrusted()
	if s2.trustedURL() != "https://myhome.duckdns.org:8443" {
		t.Error("the certificate was not loaded after a restart")
	}

	// A new address updates the record, without a new certificate.
	issued := string(ca.Issued())
	lanIPFn = func() string { return "192.168.1.9" }
	s.trustedTick()
	if ip, _, _ := duck.get(); ip != "192.168.1.9" || string(ca.Issued()) != issued || duck.txtSets != 1 {
		t.Errorf("after the address changed: ip %q, TXT set %d times", ip, duck.txtSets)
	}

	if c, st := call(s, s.trustedOff, "POST", ""); c != 200 || st["on"] != false || st["name"] != "" {
		t.Fatalf("turning off: %d %v", c, st)
	}
	if _, err := os.Stat(filepath.Join(s.home, "trusted", "settings.json")); !os.IsNotExist(err) {
		t.Error("turning off must forget the token")
	}
	if s.TrustedCertificate(&tls.ClientHelloInfo{ServerName: "myhome.duckdns.org"}) != nil {
		t.Error("turned off: the certificate must not be used")
	}
}
