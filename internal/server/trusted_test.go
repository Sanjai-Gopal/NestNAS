package server

import (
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
	"github.com/Saransh-Jainbu/nestnas/internal/desec"
)

// fakeDesec keeps record sets in memory, keyed "subname/TYPE".
type fakeDesec struct {
	mu   sync.Mutex
	sets map[string][]string
}

func (f *fakeDesec) get(key string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.sets[key]
}

func (f *fakeDesec) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Header.Get("Authorization") != "Token secret-token-1" {
		w.WriteHeader(401)
		return
	}
	switch {
	case r.Method == "GET" && r.URL.Path == "/domains/":
		if strings.HasSuffix(r.URL.Query().Get("owns_qname"), "home.dedyn.io") {
			w.Write([]byte(`[{"name":"home.dedyn.io","minimum_ttl":60}]`))
			return
		}
		w.Write([]byte(`[]`))
	case r.Method == "PATCH" && r.URL.Path == "/domains/home.dedyn.io/rrsets/":
		var sets []desec.RRset
		json.NewDecoder(r.Body).Decode(&sets)
		f.mu.Lock()
		for _, x := range sets {
			k := x.Subname + "/" + x.Type
			if len(x.Records) == 0 {
				delete(f.sets, k)
			} else {
				f.sets[k] = x.Records
			}
		}
		f.mu.Unlock()
		w.Write([]byte(`[]`))
	default:
		w.WriteHeader(404)
	}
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
	dns := &fakeDesec{sets: map[string][]string{"nas/AAAA": {"2001:db8::1"}}}
	dsrv := httptest.NewServer(dns)
	defer dsrv.Close()
	ca := acmetest.New(t, func(fqdn string) string {
		if fqdn != "_acme-challenge.nas.home.dedyn.io" {
			return ""
		}
		v := dns.get("_acme-challenge.nas/TXT")
		if len(v) != 1 {
			return ""
		}
		return strings.Trim(v[0], `"`)
	})
	t.Setenv("NESTNAS_DESEC_API", dsrv.URL)
	t.Setenv("NESTNAS_ACME_DIR", ca.Dir())
	oldNS, oldIP := desec.Nameservers, lanIPFn
	desec.Nameservers, acmePoll = nil, time.Millisecond
	lanIPFn = func() string { return "192.168.1.5" }
	defer func() { desec.Nameservers, lanIPFn, acmePoll = oldNS, oldIP, 0 }()

	s := newTestServer(t, t.TempDir())
	s.home = t.TempDir()
	s.TLSPort = 8443
	s.trust.started, s.trust.wake = true, make(chan struct{}, 1) // no background loop: tick by hand

	if c, out := call(s, s.trustedAPI, "POST", `{"name":"nas.home.dedyn.io","token":"wrong-token"}`); c != 400 || !strings.Contains(out["error"].(string), "token") {
		t.Fatalf("a wrong token must be refused: %d %v", c, out)
	}
	if c, _ := call(s, s.trustedAPI, "POST", `{"name":"nas.example.com","token":"secret-token-1"}`); c != 400 {
		t.Fatal("a name outside the deSEC account must be refused")
	}
	if c, _ := call(s, s.trustedAPI, "POST", `{"name":"bad name","token":"secret-token-1"}`); c != 400 {
		t.Fatal("an invalid name must be refused")
	}
	if c, out := call(s, s.trustedAPI, "POST", `{"name":"NAS.home.dedyn.io.","token":"secret-token-1"}`); c != 200 || out["name"] != "nas.home.dedyn.io" {
		t.Fatalf("turning on failed: %d %v", c, out)
	}
	if fi, err := os.Stat(filepath.Join(s.home, "trusted", "settings.json")); err != nil || (fi.Mode().Perm()&0o077 != 0 && os.PathSeparator == '/') {
		t.Fatalf("the token file must be private: %v %v", err, fi)
	}

	s.trustedTick()
	_, st := call(s, s.trustedAPI, "GET", "")
	if st["on"] != true || st["url"] != "https://nas.home.dedyn.io:8443" || st["message"] != "" {
		t.Fatalf("status after setup: %v", st)
	}
	if a := dns.get("nas/A"); len(a) != 1 || a[0] != "192.168.1.5" {
		t.Errorf("A record: %v", a)
	}
	if dns.get("nas/AAAA") != nil {
		t.Error("the IPv6 record must be removed")
	}
	if dns.get("_acme-challenge.nas/TXT") != nil {
		t.Error("the check record must be removed afterwards")
	}
	if c := s.TrustedCertificate(&tls.ClientHelloInfo{ServerName: "nas.home.dedyn.io"}); c == nil || c.Leaf.DNSNames[0] != "nas.home.dedyn.io" {
		t.Error("the trusted name must get the Let's Encrypt certificate")
	}
	for _, n := range []string{"", "192.168.1.5", "other.dedyn.io"} {
		if s.TrustedCertificate(&tls.ClientHelloInfo{ServerName: n}) != nil {
			t.Errorf("%q must keep the NestNAS certificate", n)
		}
	}
	if u := s.deviceURLs(); len(u) == 0 || u[0] != "https://nas.home.dedyn.io:8443" {
		t.Errorf("phones should be offered the trusted address first: %v", u)
	}

	// A restart loads the saved certificate.
	s2 := newTestServer(t, t.TempDir())
	s2.home, s2.TLSPort = s.home, 8443
	s2.trust.wake = make(chan struct{}, 1)
	s2.trust.started = false
	s2.EnableTrusted()
	if s2.trustedURL() != "https://nas.home.dedyn.io:8443" {
		t.Error("the certificate was not loaded after a restart")
	}

	// A new address updates the record, without a new certificate.
	issued := string(ca.Issued())
	lanIPFn = func() string { return "192.168.1.9" }
	s.trustedTick()
	if a := dns.get("nas/A"); len(a) != 1 || a[0] != "192.168.1.9" || string(ca.Issued()) != issued {
		t.Errorf("after the address changed: %v", a)
	}

	if c, st := call(s, s.trustedOff, "POST", ""); c != 200 || st["on"] != false || st["name"] != "" {
		t.Fatalf("turning off: %d %v", c, st)
	}
	if _, err := os.Stat(filepath.Join(s.home, "trusted", "settings.json")); !os.IsNotExist(err) {
		t.Error("turning off must forget the token")
	}
	if s.TrustedCertificate(&tls.ClientHelloInfo{ServerName: "nas.home.dedyn.io"}) != nil {
		t.Error("turned off: the certificate must not be used")
	}
}

func TestValidDNSName(t *testing.T) {
	for n, ok := range map[string]bool{"home.dedyn.io": true, "a-b.c1.dedyn.io": true, "dedyn": false, "-a.io": false, "a_b.io": false, "a..io": false, "UPPER.io": false} {
		if validDNSName(n) != ok {
			t.Errorf("validDNSName(%q) != %v", n, ok)
		}
	}
}
