// Package acmetest is a minimal ACME server for tests: it checks every JWS signature and
// nonce and validates dns-01 against the TXT values a lookup function reports.
package acmetest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Saransh-Jainbu/nestnas/internal/acme"
)

// Server is a minimal ACME server: it checks every JWS signature and nonce, and validates the
// dns-01 challenge against the TXT records the solver published.
type Server struct {
	t       *testing.T
	srv     *httptest.Server
	mu      sync.Mutex
	nonces  map[string]bool
	n       int
	acct    *ecdsa.PublicKey
	lookup  func(string) string // the TXT value published for a name
	token   string
	name    string
	status  string // authz status
	ready   bool
	issued  []byte
	badOnce bool // reject the first nonce to test the retry
	caKey   *ecdsa.PrivateKey
}

func (f *Server) nonce() string {
	f.n++
	n := fmt.Sprintf("n%d", f.n)
	f.nonces[n] = true
	return n
}

func (f *Server) url(p string) string { return f.srv.URL + p }

// Dir is the directory address to give the client.
func (f *Server) Dir() string { return f.url("/dir") }

// Issued is the last certificate issued, PEM.
func (f *Server) Issued() []byte { f.mu.Lock(); defer f.mu.Unlock(); return f.issued }

func (f *Server) verify(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	var env struct{ Protected, Payload, Signature string }
	body, _ := io.ReadAll(r.Body)
	if r.Header.Get("Content-Type") != "application/jose+json" || json.Unmarshal(body, &env) != nil {
		f.t.Errorf("bad envelope for %s", r.URL.Path)
		return nil, false
	}
	pb, _ := base64.RawURLEncoding.DecodeString(env.Protected)
	var prot struct {
		Alg, Nonce, URL, Kid string
		JWK                  *struct{ Crv, Kty, X, Y string }
	}
	if err := json.Unmarshal(pb, &prot); err != nil {
		f.t.Fatal(err)
	}
	if prot.Alg != "ES256" || prot.URL != f.url(r.URL.Path) {
		f.t.Errorf("bad protected header %s", pb)
	}
	if !f.nonces[prot.Nonce] || f.badOnce {
		f.badOnce = false
		w.Header().Set("Replay-Nonce", f.nonce())
		w.WriteHeader(400)
		fmt.Fprint(w, `{"type":"urn:ietf:params:acme:error:badNonce","detail":"bad nonce"}`)
		return nil, false
	}
	delete(f.nonces, prot.Nonce)
	var key *ecdsa.PublicKey
	if prot.JWK != nil {
		x, _ := base64.RawURLEncoding.DecodeString(prot.JWK.X)
		y, _ := base64.RawURLEncoding.DecodeString(prot.JWK.Y)
		var err error
		if key, err = ecdsa.ParseUncompressedPublicKey(elliptic.P256(), append(append([]byte{4}, x...), y...)); err != nil {
			f.t.Fatal(err)
		}
		if prot.Kid != "" {
			f.t.Error("both jwk and kid")
		}
	} else {
		if prot.Kid != f.url("/acct/1") || f.acct == nil {
			f.t.Errorf("bad kid %q", prot.Kid)
		}
		key = f.acct
	}
	sig, _ := base64.RawURLEncoding.DecodeString(env.Signature)
	h := sha256.Sum256([]byte(env.Protected + "." + env.Payload))
	if len(sig) != 64 || !ecdsa.Verify(key, h[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		f.t.Errorf("signature check failed for %s", r.URL.Path)
		w.WriteHeader(400)
		return nil, false
	}
	if f.acct == nil {
		f.acct = key
	}
	pl, _ := base64.RawURLEncoding.DecodeString(env.Payload)
	w.Header().Set("Replay-Nonce", f.nonce())
	return pl, true
}

// New starts the server; lookup reports the TXT value currently published for a name.
func New(t *testing.T, lookup func(fqdn string) string) *Server {
	f := &Server{t: t, nonces: map[string]bool{}, lookup: lookup, token: "tok-123", status: "pending", badOnce: true}
	f.caKey, _ = acme.NewKey()
	mux := http.NewServeMux()
	mux.HandleFunc("/dir", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"newNonce":%q,"newAccount":%q,"newOrder":%q}`, f.url("/nonce"), f.url("/acct"), f.url("/order"))
	})
	mux.HandleFunc("/nonce", func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		w.Header().Set("Replay-Nonce", f.nonce())
	})
	h := func(fn func(w http.ResponseWriter, pl []byte)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			f.mu.Lock()
			defer f.mu.Unlock()
			if pl, ok := f.verify(w, r); ok {
				fn(w, pl)
			}
		}
	}
	mux.HandleFunc("/acct", h(func(w http.ResponseWriter, pl []byte) {
		if !strings.Contains(string(pl), `"termsOfServiceAgreed":true`) {
			t.Errorf("terms not agreed: %s", pl)
		}
		w.Header().Set("Location", f.url("/acct/1"))
		w.WriteHeader(201)
		fmt.Fprint(w, `{"status":"valid"}`)
	}))
	mux.HandleFunc("/order", h(func(w http.ResponseWriter, pl []byte) {
		var req struct {
			Identifiers []struct{ Type, Value string }
		}
		json.Unmarshal(pl, &req)
		f.name = req.Identifiers[0].Value
		w.Header().Set("Location", f.url("/order/1"))
		w.WriteHeader(201)
		fmt.Fprintf(w, `{"status":"pending","authorizations":[%q],"finalize":%q}`, f.url("/authz/1"), f.url("/finalize"))
	}))
	mux.HandleFunc("/authz/1", h(func(w http.ResponseWriter, pl []byte) {
		fmt.Fprintf(w, `{"status":%q,"identifier":{"type":"dns","value":%q},"challenges":[{"type":"http-01","url":"x","token":"t"},{"type":"dns-01","url":%q,"token":%q,"status":"pending"}]}`, f.status, f.name, f.url("/chall/1"), f.token)
	}))
	mux.HandleFunc("/chall/1", h(func(w http.ResponseWriter, pl []byte) {
		want := acme.TXTValue(f.token, f.acct)
		if f.lookup("_acme-challenge."+f.name) == want {
			f.status = "valid"
		} else {
			f.status = "invalid"
		}
		fmt.Fprint(w, `{"status":"processing"}`)
	}))
	mux.HandleFunc("/finalize", h(func(w http.ResponseWriter, pl []byte) {
		var req struct{ CSR string }
		json.Unmarshal(pl, &req)
		der, _ := base64.RawURLEncoding.DecodeString(req.CSR)
		csr, err := x509.ParseCertificateRequest(der)
		if err != nil || csr.CheckSignature() != nil || len(csr.DNSNames) != 1 || csr.DNSNames[0] != f.name {
			t.Errorf("bad CSR: %v", err)
		}
		tmpl := &x509.Certificate{SerialNumber: big.NewInt(7), Subject: pkix.Name{CommonName: f.name}, DNSNames: csr.DNSNames, NotBefore: time.Now(), NotAfter: time.Now().Add(90 * 24 * time.Hour)}
		cd, _ := x509.CreateCertificate(rand.Reader, tmpl, tmpl, csr.PublicKey, f.caKey)
		f.issued = pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cd})
		f.ready = true
		fmt.Fprint(w, `{"status":"processing"}`)
	}))
	mux.HandleFunc("/order/1", h(func(w http.ResponseWriter, pl []byte) {
		if f.ready {
			fmt.Fprintf(w, `{"status":"valid","certificate":%q}`, f.url("/cert/1"))
			return
		}
		fmt.Fprint(w, `{"status":"processing"}`)
	}))
	mux.HandleFunc("/cert/1", h(func(w http.ResponseWriter, pl []byte) {
		if len(pl) != 0 {
			t.Error("certificate download must be POST-as-GET")
		}
		w.Write(f.issued)
	}))
	f.srv = httptest.NewServer(mux)
	t.Cleanup(f.srv.Close)
	return f
}
