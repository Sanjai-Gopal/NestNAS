package duckdns

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

// fake keeps one name's addresses and TXT record, like DuckDNS.
type fake struct{ ip, ip6, txt string }

func (f *fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	if r.URL.Path != "/update" || q.Get("token") != "tok-1234-5678" || q.Get("domains") != "myhome" {
		w.Write([]byte("KO"))
		return
	}
	switch {
	case q.Get("txt") != "":
		if q.Get("clear") == "true" {
			f.txt = ""
		} else {
			f.txt = q.Get("txt")
		}
		w.Write([]byte("OK\n" + f.txt + "\nUPDATED"))
		return
	case q.Get("clear") == "true":
		f.ip, f.ip6 = "", ""
	case q.Get("ip") != "":
		f.ip = q.Get("ip")
	}
	w.Write([]byte("OK\n" + f.ip + "\n" + f.ip6 + "\nUPDATED"))
}

func TestClient(t *testing.T) {
	f := &fake{ip6: "2001:db8::1"}
	srv := httptest.NewServer(f)
	defer srv.Close()
	ctx := context.Background()
	c := &Client{Token: "tok-1234-5678", Base: srv.URL}
	if err := c.SetIP(ctx, "myhome", "192.168.1.5"); err != nil || f.ip != "192.168.1.5" || f.ip6 != "" {
		t.Fatalf("SetIP: %v %+v", err, f)
	}
	if err := c.SetTXT(ctx, "myhome", "abc"); err != nil || f.txt != "abc" {
		t.Fatalf("SetTXT: %v %+v", err, f)
	}
	if err := c.ClearTXT(ctx, "myhome"); err != nil || f.txt != "" {
		t.Fatalf("ClearTXT: %v %+v", err, f)
	}
	bad := &Client{Token: "wrong", Base: srv.URL}
	if err := bad.ClearTXT(ctx, "myhome"); err != ErrRefused {
		t.Errorf("want ErrRefused, got %v", err)
	}
	if err := c.ClearTXT(ctx, "someone-else"); err != ErrRefused {
		t.Errorf("a name outside the account: %v", err)
	}
}

func TestRejectedAddress(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("OK\n203.0.113.9\n\nNOCHANGE")) // kept the public address
	}))
	defer srv.Close()
	c := &Client{Token: "t", Base: srv.URL}
	if err := c.SetIP(context.Background(), "myhome", "192.168.1.5"); err == nil {
		t.Error("an address DuckDNS did not take must be reported")
	}
}

func TestSub(t *testing.T) {
	for in, want := range map[string]string{"myhome": "myhome", "MyHome.DuckDNS.org.": "myhome", " my-home.duckdns.org ": "my-home", "a.b.duckdns.org": "", "home.example.com": "", "-x": "", "": ""} {
		if g := Sub(in); g != want {
			t.Errorf("Sub(%q)=%q want %q", in, g, want)
		}
	}
}
