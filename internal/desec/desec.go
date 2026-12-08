// Package desec manages DNS records at deSEC (desec.io), a free non-profit DNS host. NestNAS
// uses it to point a name such as home.dedyn.io at this computer and to publish the record
// Let's Encrypt checks before it issues a certificate.
package desec

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"time"
)

// API is deSEC's API address.
const API = "https://desec.io/api/v1"

// Nameservers answer for every deSEC domain; used to see when a change is published.
var Nameservers = []string{"ns1.desec.io:53", "ns2.desec.org:53"}

// ErrToken means deSEC refused the token.
var ErrToken = errors.New("deSEC did not accept the token. Copy it again from desec.io (Token management)")

// Client is a deSEC account, identified by an API token.
type Client struct {
	Token string
	Base  string // default API
	HTTP  *http.Client
}

// RRset is one set of records. Records empty with TTL 0 deletes the set.
type RRset struct {
	Subname string   `json:"subname"`
	Type    string   `json:"type"`
	TTL     int      `json:"ttl,omitempty"`
	Records []string `json:"records"`
}

// Zone is the deSEC domain a name belongs to.
type Zone struct {
	Name   string // the domain at deSEC, e.g. home.dedyn.io
	Sub    string // the part of the name in front of it ("" for the domain itself)
	MinTTL int
}

func (c *Client) do(ctx context.Context, method, path string, body interface{}, out interface{}) error {
	base := c.Base
	if base == "" {
		base = API
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	var data []byte
	if body != nil {
		data, _ = json.Marshal(body)
	}
	for attempt := 0; ; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, base+path, bytes.NewReader(data))
		if err != nil {
			return err
		}
		req.Header.Set("Authorization", "Token "+c.Token)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		resp, err := hc.Do(req)
		if err != nil {
			return fmt.Errorf("could not reach deSEC: %v", err)
		}
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
		resp.Body.Close()
		switch {
		case resp.StatusCode == 429 && attempt < 2:
			wait, _ := strconv.Atoi(resp.Header.Get("Retry-After"))
			if wait < 1 || wait > 120 {
				wait = 10
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Duration(wait) * time.Second):
			}
			continue
		case resp.StatusCode == 401 || resp.StatusCode == 403:
			return ErrToken
		case resp.StatusCode >= 400:
			msg := strings.TrimSpace(string(b))
			if len(msg) > 300 {
				msg = msg[:300]
			}
			return fmt.Errorf("deSEC refused the change (HTTP %d): %s", resp.StatusCode, msg)
		}
		if out != nil && len(b) > 0 {
			return json.Unmarshal(b, out)
		}
		return nil
	}
}

// FindZone finds which of the account's domains holds name.
func (c *Client) FindZone(ctx context.Context, name string) (Zone, error) {
	var ds []struct {
		Name       string `json:"name"`
		MinimumTTL int    `json:"minimum_ttl"`
	}
	if err := c.do(ctx, "GET", "/domains/?owns_qname="+name, nil, &ds); err != nil {
		return Zone{}, err
	}
	if len(ds) == 0 {
		return Zone{}, fmt.Errorf("%s is not in this deSEC account. Check the name, or add it at desec.io first", name)
	}
	z := Zone{Name: ds[0].Name, MinTTL: ds[0].MinimumTTL}
	if name != z.Name {
		z.Sub = strings.TrimSuffix(name, "."+z.Name)
	}
	if z.MinTTL < 60 {
		z.MinTTL = 3600
	}
	return z, nil
}

// Set creates, replaces or deletes several record sets of one domain in a single change.
func (c *Client) Set(ctx context.Context, zone string, sets []RRset) error {
	return c.do(ctx, "PATCH", "/domains/"+zone+"/rrsets/", sets, nil)
}

// Sub joins a label in front of a subname ("" is the domain itself).
func Sub(label, sub string) string {
	if sub == "" {
		return label
	}
	if label == "" {
		return sub
	}
	return label + "." + sub
}

// WaitTXT asks deSEC's own nameservers until fqdn has the TXT value, or the context ends.
// Lookups that fail outright (DNS blocked on this network) are not fatal: it then just waits.
func WaitTXT(ctx context.Context, fqdn, value string) {
	if len(Nameservers) == 0 {
		return
	}
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		ok := true
		for _, ns := range Nameservers {
			ns := ns
			r := &net.Resolver{PreferGo: true, Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
				var d net.Dialer
				return d.DialContext(ctx, network, ns)
			}}
			lctx, cancel := context.WithTimeout(ctx, 5*time.Second)
			vals, _ := r.LookupTXT(lctx, fqdn)
			cancel()
			found := false
			for _, v := range vals {
				found = found || v == value
			}
			ok = ok && found
		}
		if ok {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
