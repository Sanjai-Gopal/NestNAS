// Package duckdns manages a free DuckDNS name (name.duckdns.org): NestNAS points it at this
// computer and publishes the TXT record Let's Encrypt checks before it issues a certificate.
// API: https://www.duckdns.org/spec.jsp
package duckdns

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// API is DuckDNS's address. Suffix is the part every DuckDNS name ends with.
const (
	API    = "https://www.duckdns.org"
	Suffix = ".duckdns.org"
)

// ErrRefused means DuckDNS answered KO: the name is not in this account or the token is wrong.
var ErrRefused = errors.New("DuckDNS refused the name or token. Check both on duckdns.org (the token is at the top of the page after you sign in)")

// Client is one DuckDNS account, identified by its token.
type Client struct {
	Token string
	Base  string // default API
	HTTP  *http.Client
}

// Sub turns "myhome", "myhome.duckdns.org" or "MyHome.DuckDNS.org." into "myhome".
// It returns "" if the name is not a DuckDNS name.
func Sub(name string) string {
	n := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(name)), ".")
	n = strings.TrimSuffix(n, Suffix)
	if n == "" || len(n) > 63 || n[0] == '-' || n[len(n)-1] == '-' {
		return ""
	}
	for _, c := range n {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return ""
		}
	}
	return n
}

// update calls /update and returns the lines of the verbose answer after "OK".
func (c *Client) update(ctx context.Context, q url.Values) ([]string, error) {
	base := c.Base
	if base == "" {
		base = API
	}
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 30 * time.Second}
	}
	q.Set("token", c.Token)
	q.Set("verbose", "true")
	req, err := http.NewRequestWithContext(ctx, "GET", base+"/update?"+q.Encode(), nil)
	if err != nil {
		return nil, err
	}
	resp, err := hc.Do(req)
	if err != nil {
		return nil, fmt.Errorf("could not reach DuckDNS: %v", strings.Replace(err.Error(), c.Token, "…", -1))
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("DuckDNS is not answering properly (HTTP %d). NestNAS will try again later", resp.StatusCode)
	}
	var lines []string
	sc := bufio.NewScanner(io.LimitReader(resp.Body, 4096))
	for sc.Scan() {
		lines = append(lines, strings.TrimSpace(sc.Text()))
	}
	if len(lines) == 0 || lines[0] != "OK" {
		return nil, ErrRefused
	}
	return lines[1:], nil
}

// SetIP points the name at ip (IPv4) and removes any IPv6 address, so phones use ip.
func (c *Client) SetIP(ctx context.Context, sub, ip string) error {
	got, err := c.update(ctx, url.Values{"domains": {sub}, "ip": {ip}})
	if err != nil {
		return err
	}
	if len(got) >= 2 && got[1] != "" { // an IPv6 address is set: clear both, then set ip again
		if _, err := c.update(ctx, url.Values{"domains": {sub}, "clear": {"true"}}); err != nil {
			return err
		}
		if got, err = c.update(ctx, url.Values{"domains": {sub}, "ip": {ip}}); err != nil {
			return err
		}
	}
	if len(got) >= 1 && got[0] != ip {
		return fmt.Errorf("DuckDNS did not accept this computer's home-network address %s", ip)
	}
	return nil
}

// SetTXT publishes the TXT record (DuckDNS has one per name, shared by every name below it).
func (c *Client) SetTXT(ctx context.Context, sub, value string) error {
	_, err := c.update(ctx, url.Values{"domains": {sub}, "txt": {value}})
	return err
}

// ClearTXT removes the TXT record. It also works as a harmless check of the name and token.
func (c *Client) ClearTXT(ctx context.Context, sub string) error {
	_, err := c.update(ctx, url.Values{"domains": {sub}, "txt": {"x"}, "clear": {"true"}})
	return err
}

// LookupNS finds DuckDNS's nameservers; a variable so tests can skip the network (return nil).
var LookupNS = func(ctx context.Context) []string {
	out := []string{} // empty, not nil: nil means "don't wait" (tests)
	ns, err := net.DefaultResolver.LookupNS(ctx, "duckdns.org")
	if err != nil {
		return out
	}
	for _, n := range ns {
		if len(out) < 4 {
			out = append(out, net.JoinHostPort(strings.TrimSuffix(n.Host, "."), "53"))
		}
	}
	return out
}

// WaitTXT asks DuckDNS's own nameservers until fqdn has the TXT value, or the context ends.
// If the nameservers can't be asked (DNS blocked on this network) it waits 30 seconds instead.
func WaitTXT(ctx context.Context, fqdn, value string) {
	servers := LookupNS(ctx)
	if servers == nil {
		return
	}
	if len(servers) == 0 {
		select {
		case <-ctx.Done():
		case <-time.After(30 * time.Second):
		}
		return
	}
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()
	for {
		ok := true
		for _, ns := range servers {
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
