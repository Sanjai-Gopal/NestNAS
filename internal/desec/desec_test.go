package desec

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestFindZoneAndSet(t *testing.T) {
	var got []RRset
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Token good" {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/domains/":
			if r.URL.Query().Get("owns_qname") == "nas.home.dedyn.io" {
				w.Write([]byte(`[{"name":"home.dedyn.io","minimum_ttl":60}]`))
			} else {
				w.Write([]byte(`[]`))
			}
		case r.Method == "PATCH" && r.URL.Path == "/domains/home.dedyn.io/rrsets/":
			b, _ := io.ReadAll(r.Body)
			if err := json.Unmarshal(b, &got); err != nil {
				t.Error(err)
			}
			w.Write([]byte(`[]`))
		default:
			w.WriteHeader(404)
		}
	}))
	defer srv.Close()
	ctx := context.Background()
	c := &Client{Token: "good", Base: srv.URL}
	z, err := c.FindZone(ctx, "nas.home.dedyn.io")
	if err != nil || z.Name != "home.dedyn.io" || z.Sub != "nas" || z.MinTTL != 60 {
		t.Fatalf("got %+v %v", z, err)
	}
	if _, err := c.FindZone(ctx, "other.example"); err == nil {
		t.Error("a name outside the account must be refused")
	}
	if err := c.Set(ctx, z.Name, []RRset{{Subname: "nas", Type: "A", TTL: 60, Records: []string{"192.168.1.5"}}, {Subname: "nas", Type: "AAAA", Records: []string{}}}); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Records[0] != "192.168.1.5" || got[1].Records == nil || len(got[1].Records) != 0 {
		t.Errorf("sent %+v", got)
	}
	bad := &Client{Token: "bad", Base: srv.URL}
	if _, err := bad.FindZone(ctx, "nas.home.dedyn.io"); err != ErrToken {
		t.Errorf("want ErrToken, got %v", err)
	}
}

func TestSub(t *testing.T) {
	for _, c := range [][3]string{{"_acme-challenge", "", "_acme-challenge"}, {"_acme-challenge", "nas", "_acme-challenge.nas"}, {"", "nas", "nas"}} {
		if g := Sub(c[0], c[1]); g != c[2] {
			t.Errorf("Sub(%q,%q)=%q", c[0], c[1], g)
		}
	}
}
