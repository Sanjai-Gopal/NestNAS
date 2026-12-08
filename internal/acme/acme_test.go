package acme_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Saransh-Jainbu/nestnas/internal/acme"
	"github.com/Saransh-Jainbu/nestnas/internal/acme/acmetest"
)

type mapSolver struct {
	mu      sync.Mutex
	txt     map[string]string
	cleaned []string
	wrong   bool
}

func (s *mapSolver) Present(ctx context.Context, fqdn, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.wrong {
		value = "nope"
	}
	s.txt[fqdn] = value
	return nil
}

func (s *mapSolver) get(fqdn string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.txt[fqdn]
}

func (s *mapSolver) CleanUp(ctx context.Context, fqdn string) error {
	s.cleaned = append(s.cleaned, fqdn)
	return nil
}

func TestObtain(t *testing.T) {
	s := &mapSolver{txt: map[string]string{}}
	f := acmetest.New(t, s.get)
	ak, _ := acme.NewKey()
	ck, _ := acme.NewKey()
	c := &acme.Client{DirURL: f.Dir(), Key: ak, Poll: time.Millisecond}
	chain, err := c.Obtain(context.Background(), "myhome.duckdns.org", ck, s)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := pem.Decode(chain)
	cert, err := x509.ParseCertificate(b.Bytes)
	if err != nil || cert.DNSNames[0] != "myhome.duckdns.org" {
		t.Fatalf("got %v %v", err, cert)
	}
	if !cert.PublicKey.(*ecdsa.PublicKey).Equal(&ck.PublicKey) {
		t.Error("certificate is not for the certificate key")
	}
	if len(s.cleaned) != 1 || s.cleaned[0] != "_acme-challenge.myhome.duckdns.org" {
		t.Errorf("challenge record not removed: %v", s.cleaned)
	}
}

func TestObtainFailsWhenTheRecordIsWrong(t *testing.T) {
	s := &mapSolver{txt: map[string]string{}, wrong: true}
	f := acmetest.New(t, s.get)
	ak, _ := acme.NewKey()
	ck, _ := acme.NewKey()
	c := &acme.Client{DirURL: f.Dir(), Key: ak, Poll: time.Millisecond}
	if _, err := c.Obtain(context.Background(), "myhome.duckdns.org", ck, s); err == nil {
		t.Fatal("expected the check to fail")
	}
	if len(s.cleaned) != 1 {
		t.Error("challenge record not removed after a failure")
	}
}

// RFC 7638 section 3.1 example uses RSA; check the EC form and thumbprint shape instead.
func TestJWKAndThumbprint(t *testing.T) {
	k, _ := acme.NewKey()
	j := acme.JWK(&k.PublicKey)
	var m map[string]string
	if err := json.Unmarshal([]byte(j), &m); err != nil || m["kty"] != "EC" || m["crv"] != "P-256" || len(m["x"]) != 43 || len(m["y"]) != 43 {
		t.Fatalf("bad JWK %s", j)
	}
	if !strings.HasPrefix(j, `{"crv":`) {
		t.Error("members must be in lexicographic order")
	}
	if len(acme.Thumbprint(&k.PublicKey)) != 43 || len(acme.TXTValue("t", &k.PublicKey)) != 43 {
		t.Error("thumbprint and TXT value are base64url SHA-256")
	}
}
