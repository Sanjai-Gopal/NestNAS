package server

import (
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Saransh-Jainbu/nestnas/internal/acme"
	"github.com/Saransh-Jainbu/nestnas/internal/config"
	"github.com/Saransh-Jainbu/nestnas/internal/desec"
)

// ---------- trusted address: a real Let's Encrypt certificate for a name at deSEC ----------
//
// The owner gives a name they hold at deSEC (free, e.g. home.dedyn.io) and a deSEC token.
// NestNAS points the name at this computer's private network address and gets a certificate
// with the dns-01 check, so phones open https://name:8443 without installing anything. The
// certificate is only served to clients that ask for that name; IP addresses keep the
// NestNAS certificate. Nothing is contacted until the owner turns this on, and afterwards
// only when the address changes or the certificate needs renewing.

type trustedSettings struct {
	Name  string `json:"name"`
	Token string `json:"token"`
}

type trustedState struct {
	mu        sync.Mutex
	set       trustedSettings
	cert      *tls.Certificate
	certName  string
	notBefore time.Time
	notAfter  time.Time
	ip        string    // address the name points at, after the last successful update
	busy      bool      // a change is being made now
	step      string    // what is happening, while busy
	msg       string    // last problem in plain English, "" when everything worked
	nextTry   time.Time // after a failure: wait before contacting deSEC or Let's Encrypt again
	wake      chan struct{}
	started   bool
}

func (s *Server) trustedDir() string { return filepath.Join(s.home, "trusted") }

func acmeDirectory() string {
	if d := os.Getenv("NESTNAS_ACME_DIR"); d != "" {
		return d
	}
	return acme.LetsEncrypt
}

func desecClient(token string) *desec.Client {
	return &desec.Client{Token: token, Base: os.Getenv("NESTNAS_DESEC_API")}
}

// EnableTrusted loads a saved trusted address and starts keeping it up to date. Called once
// HTTPS is on.
func (s *Server) EnableTrusted() {
	t := &s.trust
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.started || s.home == "" {
		return
	}
	t.started = true
	t.wake = make(chan struct{}, 1)
	if b, err := os.ReadFile(filepath.Join(s.trustedDir(), "settings.json")); err == nil {
		_ = json.Unmarshal(b, &t.set)
	}
	if t.set.Name != "" {
		s.loadTrustedCertLocked()
	}
	go s.trustedLoop()
}

func (s *Server) loadTrustedCertLocked() {
	t := &s.trust
	d := s.trustedDir()
	c, err := tls.LoadX509KeyPair(filepath.Join(d, "cert.pem"), filepath.Join(d, "key.pem"))
	if err != nil {
		return
	}
	leaf, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil || leaf.VerifyHostname(t.set.Name) != nil {
		return
	}
	c.Leaf = leaf
	t.cert, t.certName, t.notBefore, t.notAfter = &c, t.set.Name, leaf.NotBefore, leaf.NotAfter
}

// TrustedCertificate returns the Let's Encrypt certificate for a client that asked for the
// trusted name, or nil (the NestNAS certificate is used then).
func (s *Server) TrustedCertificate(h *tls.ClientHelloInfo) *tls.Certificate {
	t := &s.trust
	t.mu.Lock()
	defer t.mu.Unlock()
	name := strings.TrimSuffix(strings.ToLower(h.ServerName), ".")
	if t.cert == nil || name == "" || name != t.certName || name != t.set.Name || time.Now().After(t.notAfter) {
		return nil
	}
	return t.cert
}

// trustedURL is the address phones should use, once the certificate is in place.
func (s *Server) trustedURL() string {
	t := &s.trust
	t.mu.Lock()
	defer t.mu.Unlock()
	if s.TLSPort <= 0 || t.cert == nil || t.certName != t.set.Name || time.Now().After(t.notAfter) {
		return ""
	}
	return "https://" + net.JoinHostPort(t.set.Name, itoa(s.TLSPort))
}

func (s *Server) wakeTrusted() {
	select {
	case s.trust.wake <- struct{}{}:
	default:
	}
}

func (s *Server) trustedLoop() {
	for {
		s.trustedTick()
		select {
		case <-s.trust.wake:
		case <-time.After(time.Minute):
		}
	}
}

// lanIPFn and acmePoll are variables so tests can fake the network and skip the waits.
var (
	lanIPFn  = lanIP
	acmePoll time.Duration
)

// lanIP is this computer's private IPv4 address on the network with the default route.
func lanIP() string {
	gw, gi := defaultGateway()
	n := mainNet(localIfaces(), gi, gw)
	if n == nil {
		return ""
	}
	ip := net.ParseIP(n.IP)
	if ip == nil || ip.To4() == nil || !ip.IsPrivate() {
		return ""
	}
	return ip.String()
}

// trustedTick updates the address and gets or renews the certificate when needed.
func (s *Server) trustedTick() {
	t := &s.trust
	t.mu.Lock()
	set := t.set
	if set.Name == "" || t.busy || time.Now().Before(t.nextTry) {
		t.mu.Unlock()
		return
	}
	ip := lanIPFn()
	if ip == "" {
		t.msg = "This computer is not connected to a home network, so the name can't point to it."
		t.mu.Unlock()
		return
	}
	needDNS := ip != t.ip
	needCert := t.cert == nil || t.certName != set.Name || time.Now().After(t.notAfter.Add(-t.notAfter.Sub(t.notBefore)/3))
	if !needDNS && !needCert {
		t.mu.Unlock()
		return
	}
	t.busy, t.step = true, "Contacting deSEC"
	t.mu.Unlock()

	err := s.trustedWork(set, ip, needDNS, needCert)

	t.mu.Lock()
	defer t.mu.Unlock()
	t.busy, t.step = false, ""
	if t.set != set { // changed or turned off meanwhile; the next tick starts over
		return
	}
	if err != nil {
		t.msg = trustedProblem(err)
		wait := 30 * time.Minute
		if errors.Is(err, desec.ErrToken) {
			wait = 6 * time.Hour
		}
		t.nextTry = time.Now().Add(wait)
		return
	}
	t.msg, t.nextTry = "", time.Time{}
}

func (s *Server) trustedStep(msg string) {
	s.trust.mu.Lock()
	s.trust.step = msg
	s.trust.mu.Unlock()
}

func (s *Server) trustedWork(set trustedSettings, ip string, needDNS, needCert bool) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	dc := desecClient(set.Token)
	z, err := dc.FindZone(ctx, set.Name)
	if err != nil {
		return err
	}
	if needDNS {
		s.trustedStep("Pointing " + set.Name + " to this computer")
		// Only the private address: drop any IPv6 record (deSEC may have set one at signup), or
		// phones could try that first and fail.
		if err := dc.Set(ctx, z.Name, []desec.RRset{
			{Subname: z.Sub, Type: "A", TTL: z.MinTTL, Records: []string{ip}},
			{Subname: z.Sub, Type: "AAAA", Records: []string{}},
		}); err != nil {
			return err
		}
		s.trust.mu.Lock()
		if s.trust.set == set {
			s.trust.ip = ip
		}
		s.trust.mu.Unlock()
	}
	if !needCert {
		return nil
	}
	s.trustedStep("Getting a certificate from Let's Encrypt")
	dir := s.trustedDir()
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	ak, err := loadOrMakeKey(filepath.Join(dir, "account.key"))
	if err != nil {
		return err
	}
	ck, err := acme.NewKey()
	if err != nil {
		return err
	}
	ac := &acme.Client{DirURL: acmeDirectory(), Key: ak, Poll: acmePoll}
	chain, err := ac.Obtain(ctx, set.Name, ck, &desecSolver{c: dc, z: z, s: s})
	if err != nil {
		return err
	}
	kd, err := x509.MarshalECPrivateKey(ck)
	if err != nil {
		return err
	}
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: kd})
	c, err := tls.X509KeyPair(chain, keyPEM)
	if err != nil {
		return err
	}
	leaf, err := x509.ParseCertificate(c.Certificate[0])
	if err != nil {
		return err
	}
	c.Leaf = leaf
	s.trust.mu.Lock()
	defer s.trust.mu.Unlock()
	if s.trust.set != set { // turned off or changed while we waited: keep nothing
		return nil
	}
	if err := writeFileAtomic(filepath.Join(dir, "key.pem"), keyPEM, 0o600); err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(dir, "cert.pem"), chain, 0o644); err != nil {
		return err
	}
	s.trust.cert, s.trust.certName, s.trust.notBefore, s.trust.notAfter = &c, set.Name, leaf.NotBefore, leaf.NotAfter
	return nil
}

type desecSolver struct {
	c *desec.Client
	z desec.Zone
	s *Server
}

func (d *desecSolver) Present(ctx context.Context, fqdn, value string) error {
	if err := d.c.Set(ctx, d.z.Name, []desec.RRset{{Subname: desec.Sub("_acme-challenge", d.z.Sub), Type: "TXT", TTL: d.z.MinTTL, Records: []string{`"` + value + `"`}}}); err != nil {
		return err
	}
	d.s.trustedStep("Waiting for deSEC to publish the check record")
	wctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	desec.WaitTXT(wctx, fqdn, value)
	d.s.trustedStep("Let's Encrypt is checking the name")
	return nil
}

func (d *desecSolver) CleanUp(ctx context.Context, fqdn string) error {
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	return d.c.Set(ctx, d.z.Name, []desec.RRset{{Subname: desec.Sub("_acme-challenge", d.z.Sub), Type: "TXT", Records: []string{}}})
}

func loadOrMakeKey(path string) (*ecdsa.PrivateKey, error) {
	if b, err := os.ReadFile(path); err == nil {
		if blk, _ := pem.Decode(b); blk != nil {
			if k, err := x509.ParseECPrivateKey(blk.Bytes); err == nil {
				return k, nil
			}
		}
	}
	k, err := acme.NewKey()
	if err != nil {
		return nil, err
	}
	der, err := x509.MarshalECPrivateKey(k)
	if err != nil {
		return nil, err
	}
	return k, writeFileAtomic(path, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der}), 0o600)
}

func writeFileAtomic(path string, data []byte, mode os.FileMode) error {
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, mode); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

// trustedProblem turns an error into a sentence for the dashboard.
func trustedProblem(err error) string {
	var p *acme.Problem
	if errors.As(err, &p) {
		switch {
		case strings.HasSuffix(p.Type, ":rateLimited"):
			return "Let's Encrypt asked NestNAS to slow down. It will try again later by itself."
		case strings.HasSuffix(p.Type, ":dns"), strings.HasSuffix(p.Type, ":unauthorized"), strings.HasSuffix(p.Type, ":incorrectResponse"):
			return "Let's Encrypt could not confirm the name yet: " + p.Detail
		}
		return "Let's Encrypt refused: " + p.Detail
	}
	return err.Error()
}

// validDNSName accepts lowercase host names like home.dedyn.io.
func validDNSName(n string) bool {
	if len(n) < 4 || len(n) > 253 || !strings.Contains(n, ".") {
		return false
	}
	for _, l := range strings.Split(n, ".") {
		if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, c := range l {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func validToken(tok string) bool {
	if len(tok) < 8 || len(tok) > 200 {
		return false
	}
	for _, c := range tok {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.') {
			return false
		}
	}
	return true
}

func (s *Server) trustedStatus() map[string]interface{} {
	url := s.trustedURL()
	t := &s.trust
	t.mu.Lock()
	defer t.mu.Unlock()
	out := map[string]interface{}{
		"available": s.TLSPort > 0 && t.started,
		"name":      t.set.Name,
		"on":        url != "",
		"url":       url,
		"ip":        t.ip,
		"busy":      t.busy,
		"step":      t.step,
		"message":   t.msg,
	}
	if url != "" {
		out["expires"] = t.notAfter.UTC().Format(time.RFC3339)
	}
	return out
}

// GET /api/trusted: status. POST: turn on or change (name, token).
func (s *Server) trustedAPI(w http.ResponseWriter, r *http.Request, u config.User) {
	if r.Method == "GET" {
		jsonOut(w, 200, s.trustedStatus())
		return
	}
	if r.Method != "POST" {
		jerr(w, 405, "method not allowed")
		return
	}
	if s.TLSPort <= 0 || !s.trust.started {
		jerr(w, 400, "HTTPS is turned off, so a trusted address can't be used.")
		return
	}
	var req trustedSettings
	if !readJSON(w, r, &req) {
		return
	}
	req.Name = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(req.Name)), ".")
	req.Token = strings.TrimSpace(req.Token)
	if !validDNSName(req.Name) {
		jerr(w, 400, "Enter the full name from deSEC, for example myhome.dedyn.io")
		return
	}
	s.trust.mu.Lock()
	old := s.trust.set
	s.trust.mu.Unlock()
	if req.Token == "" && req.Name == old.Name {
		req.Token = old.Token // "Try again" with the saved token
	}
	if !validToken(req.Token) {
		jerr(w, 400, "Paste the token deSEC gave you (letters, numbers, - and _).")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	if _, err := desecClient(req.Token).FindZone(ctx, req.Name); err != nil {
		jerr(w, 400, err.Error())
		return
	}
	if err := os.MkdirAll(s.trustedDir(), 0o700); err != nil {
		jerr(w, 500, "could not save the setting")
		return
	}
	b, _ := json.Marshal(req)
	if err := writeFileAtomic(filepath.Join(s.trustedDir(), "settings.json"), b, 0o600); err != nil {
		jerr(w, 500, "could not save the setting")
		return
	}
	s.trust.mu.Lock()
	if req.Name != old.Name {
		s.trust.cert, s.trust.certName, s.trust.ip = nil, "", ""
	}
	s.trust.set, s.trust.msg, s.trust.nextTry = req, "", time.Time{}
	s.trust.mu.Unlock()
	s.wakeTrusted()
	jsonOut(w, 200, s.trustedStatus())
}

// POST /api/trusted/off: stop using the trusted address and forget the token.
func (s *Server) trustedOff(w http.ResponseWriter, r *http.Request, u config.User) {
	if r.Method != "POST" {
		jerr(w, 405, "method not allowed")
		return
	}
	d := s.trustedDir()
	for _, f := range []string{"settings.json", "cert.pem", "key.pem"} {
		_ = os.Remove(filepath.Join(d, f))
	}
	s.trust.mu.Lock()
	s.trust.set, s.trust.cert, s.trust.certName, s.trust.ip, s.trust.msg, s.trust.nextTry = trustedSettings{}, nil, "", "", "", time.Time{}
	s.trust.mu.Unlock()
	jsonOut(w, 200, s.trustedStatus())
}
