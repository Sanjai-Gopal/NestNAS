// Package acme gets certificates from Let's Encrypt (RFC 8555) with the dns-01 challenge.
//
// It is a small, standard-library-only client: one account key (ECDSA P-256, ES256), one name
// per certificate, and a Solver that publishes the challenge TXT record.
package acme

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/big"
	"net/http"
	"strings"
	"time"
)

// LetsEncrypt is the production directory; LetsEncryptStaging issues untrusted test certificates.
const (
	LetsEncrypt        = "https://acme-v02.api.letsencrypt.org/directory"
	LetsEncryptStaging = "https://acme-staging-v02.api.letsencrypt.org/directory"
)

// Solver publishes and removes the dns-01 TXT record. fqdn is "_acme-challenge.<name>" and
// value is the exact TXT string. Present should return once the record is published.
type Solver interface {
	Present(ctx context.Context, fqdn, value string) error
	CleanUp(ctx context.Context, fqdn string) error
}

// Client talks to one ACME server with one account key.
type Client struct {
	DirURL string
	Key    *ecdsa.PrivateKey
	HTTP   *http.Client
	Poll   time.Duration // wait between status checks; default 3s

	dir   struct{ NewNonce, NewAccount, NewOrder string }
	kid   string
	nonce string
}

// Problem is an error reported by the ACME server.
type Problem struct {
	Type   string `json:"type"`
	Detail string `json:"detail"`
	Status int    `json:"status"`
}

func (p *Problem) Error() string {
	return p.Detail + " (" + strings.TrimPrefix(p.Type, "urn:ietf:params:acme:error:") + ")"
}

func b64(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func pad32(n *big.Int) []byte {
	b := n.Bytes()
	out := make([]byte, 32)
	copy(out[32-len(b):], b)
	return out
}

// JWK returns the account key as a JSON Web Key, with members in the order RFC 7638 needs.
func JWK(k *ecdsa.PublicKey) string {
	p, err := k.Bytes() // 0x04, then X and Y as 32 bytes each
	if err != nil || len(p) != 65 {
		return ""
	}
	return `{"crv":"P-256","kty":"EC","x":"` + b64(p[1:33]) + `","y":"` + b64(p[33:]) + `"}`
}

// Thumbprint is the RFC 7638 SHA-256 thumbprint of the account key.
func Thumbprint(k *ecdsa.PublicKey) string {
	h := sha256.Sum256([]byte(JWK(k)))
	return b64(h[:])
}

// TXTValue is the dns-01 record value for a challenge token.
func TXTValue(token string, k *ecdsa.PublicKey) string {
	h := sha256.Sum256([]byte(token + "." + Thumbprint(k)))
	return b64(h[:])
}

// NewKey makes a P-256 key (for the account or a certificate).
func NewKey() (*ecdsa.PrivateKey, error) { return ecdsa.GenerateKey(elliptic.P256(), rand.Reader) }

func (c *Client) http() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 30 * time.Second}
}

func (c *Client) discover(ctx context.Context) error {
	if c.dir.NewOrder != "" {
		return nil
	}
	req, _ := http.NewRequestWithContext(ctx, "GET", c.DirURL, nil)
	resp, err := c.http().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	var d struct{ NewNonce, NewAccount, NewOrder string }
	if resp.StatusCode != 200 || json.NewDecoder(io.LimitReader(resp.Body, 1<<16)).Decode(&d) != nil || d.NewOrder == "" {
		return fmt.Errorf("certificate service unavailable (HTTP %d)", resp.StatusCode)
	}
	c.dir = d
	return nil
}

func (c *Client) freshNonce(ctx context.Context) error {
	req, _ := http.NewRequestWithContext(ctx, "HEAD", c.dir.NewNonce, nil)
	resp, err := c.http().Do(req)
	if err != nil {
		return err
	}
	resp.Body.Close()
	c.nonce = resp.Header.Get("Replay-Nonce")
	if c.nonce == "" {
		return errors.New("certificate service sent no nonce")
	}
	return nil
}

// post sends a signed request. payload nil means POST-as-GET (empty payload).
func (c *Client) post(ctx context.Context, url string, payload interface{}, out interface{}) (http.Header, []byte, error) {
	for attempt := 0; ; attempt++ {
		if c.nonce == "" {
			if err := c.freshNonce(ctx); err != nil {
				return nil, nil, err
			}
		}
		prot := `{"alg":"ES256","nonce":` + quote(c.nonce) + `,"url":` + quote(url)
		if c.kid != "" {
			prot += `,"kid":` + quote(c.kid) + `}`
		} else {
			prot += `,"jwk":` + JWK(&c.Key.PublicKey) + `}`
		}
		c.nonce = ""
		pl := ""
		if payload != nil {
			b, err := json.Marshal(payload)
			if err != nil {
				return nil, nil, err
			}
			pl = b64(b)
		}
		signing := b64([]byte(prot)) + "." + pl
		h := sha256.Sum256([]byte(signing))
		r, s, err := ecdsa.Sign(rand.Reader, c.Key, h[:])
		if err != nil {
			return nil, nil, err
		}
		body, _ := json.Marshal(map[string]string{"protected": b64([]byte(prot)), "payload": pl, "signature": b64(append(pad32(r), pad32(s)...))})
		req, _ := http.NewRequestWithContext(ctx, "POST", url, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/jose+json")
		resp, err := c.http().Do(req)
		if err != nil {
			return nil, nil, err
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		if err != nil {
			return nil, nil, err
		}
		c.nonce = resp.Header.Get("Replay-Nonce")
		if resp.StatusCode >= 400 {
			p := &Problem{Status: resp.StatusCode}
			if json.Unmarshal(data, p) != nil || p.Detail == "" {
				p.Detail = fmt.Sprintf("certificate service error (HTTP %d)", resp.StatusCode)
			}
			if p.Type == "urn:ietf:params:acme:error:badNonce" && attempt < 3 {
				continue
			}
			return nil, nil, p
		}
		if out != nil {
			if err := json.Unmarshal(data, out); err != nil {
				return nil, nil, fmt.Errorf("unexpected reply from the certificate service: %v", err)
			}
		}
		return resp.Header, data, nil
	}
}

func quote(s string) string { b, _ := json.Marshal(s); return string(b) }

// Register creates the account (or finds the existing one for this key).
func (c *Client) Register(ctx context.Context) error {
	if err := c.discover(ctx); err != nil {
		return err
	}
	if c.kid != "" {
		return nil
	}
	h, _, err := c.post(ctx, c.dir.NewAccount, map[string]bool{"termsOfServiceAgreed": true}, nil)
	if err != nil {
		return err
	}
	c.kid = h.Get("Location")
	if c.kid == "" {
		return errors.New("certificate service sent no account address")
	}
	return nil
}

type order struct {
	Status         string   `json:"status"`
	Authorizations []string `json:"authorizations"`
	Finalize       string   `json:"finalize"`
	Certificate    string   `json:"certificate"`
	Error          *Problem `json:"error"`
}

type authz struct {
	Status     string `json:"status"`
	Identifier struct {
		Value string `json:"value"`
	} `json:"identifier"`
	Challenges []struct {
		Type   string   `json:"type"`
		URL    string   `json:"url"`
		Token  string   `json:"token"`
		Status string   `json:"status"`
		Error  *Problem `json:"error"`
	} `json:"challenges"`
}

func (c *Client) wait(ctx context.Context) error {
	d := c.Poll
	if d == 0 {
		d = 3 * time.Second
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(d):
		return nil
	}
}

// Obtain gets a certificate for name, signed for certKey, and returns the PEM chain.
func (c *Client) Obtain(ctx context.Context, name string, certKey crypto.Signer, s Solver) ([]byte, error) {
	if err := c.Register(ctx); err != nil {
		return nil, err
	}
	var o order
	h, _, err := c.post(ctx, c.dir.NewOrder, map[string]interface{}{"identifiers": []map[string]string{{"type": "dns", "value": name}}}, &o)
	if err != nil {
		return nil, err
	}
	orderURL := h.Get("Location")
	for _, au := range o.Authorizations {
		if err := c.authorize(ctx, au, s); err != nil {
			return nil, err
		}
	}
	csr, err := x509.CreateCertificateRequest(rand.Reader, &x509.CertificateRequest{Subject: pkix.Name{CommonName: name}, DNSNames: []string{name}}, certKey)
	if err != nil {
		return nil, err
	}
	if _, _, err := c.post(ctx, o.Finalize, map[string]string{"csr": b64(csr)}, &o); err != nil {
		return nil, err
	}
	for i := 0; o.Status != "valid"; i++ {
		if o.Status == "invalid" || i > 60 {
			if o.Error != nil {
				return nil, o.Error
			}
			return nil, errors.New("the certificate was not issued")
		}
		if err := c.wait(ctx); err != nil {
			return nil, err
		}
		if _, _, err := c.post(ctx, orderURL, nil, &o); err != nil {
			return nil, err
		}
	}
	_, pemChain, err := c.post(ctx, o.Certificate, nil, nil)
	if err != nil {
		return nil, err
	}
	if !bytes.Contains(pemChain, []byte("-----BEGIN CERTIFICATE-----")) {
		return nil, errors.New("the certificate service sent no certificate")
	}
	return pemChain, nil
}

func (c *Client) authorize(ctx context.Context, url string, s Solver) error {
	var a authz
	if _, _, err := c.post(ctx, url, nil, &a); err != nil {
		return err
	}
	if a.Status == "valid" {
		return nil
	}
	idx := -1
	for i, ch := range a.Challenges {
		if ch.Type == "dns-01" {
			idx = i
		}
	}
	if idx < 0 {
		return errors.New("the certificate service offered no DNS check")
	}
	ch := a.Challenges[idx]
	fqdn := "_acme-challenge." + a.Identifier.Value
	if err := s.Present(ctx, fqdn, TXTValue(ch.Token, &c.Key.PublicKey)); err != nil {
		return err
	}
	defer func() { _ = s.CleanUp(context.Background(), fqdn) }()
	if _, _, err := c.post(ctx, ch.URL, struct{}{}, nil); err != nil {
		return err
	}
	for i := 0; ; i++ {
		if err := c.wait(ctx); err != nil {
			return err
		}
		if _, _, err := c.post(ctx, url, nil, &a); err != nil {
			return err
		}
		switch a.Status {
		case "valid":
			return nil
		case "pending", "processing":
			if i < 60 {
				continue
			}
		}
		for _, x := range a.Challenges {
			if x.Type == "dns-01" && x.Error != nil {
				return x.Error
			}
		}
		return fmt.Errorf("the domain check did not pass (%s)", a.Status)
	}
}
