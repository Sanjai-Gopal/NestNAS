package server

import (
	"encoding/binary"
	"net"
	"net/http/httptest"
	"testing"
)

func TestPrivateMAC(t *testing.T) {
	cases := map[string]bool{
		"3c:21:9c:7d:56:72": false, // vendor address
		"bc:07:1d:dd:c3:80": false,
		"da:a1:19:00:11:22": true, // locally administered (randomised by the phone)
		"02:00:00:00:00:01": true,
		"not a mac":         false,
	}
	for mac, want := range cases {
		if got := privateMAC(mac); got != want {
			t.Errorf("privateMAC(%q) = %v, want %v", mac, got, want)
		}
	}
}

func TestNormMAC(t *testing.T) {
	if got := normMAC("A-B-0C-dd-E-f"); got != "0a:0b:0c:dd:0e:0f" {
		t.Fatal(got)
	}
}

func TestDeviceKind(t *testing.T) {
	cases := map[string]string{
		"Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)": "iPhone",
		"Mozilla/5.0 (Linux; Android 14; Pixel 8)":               "Android",
		"Mozilla/5.0 (Windows NT 10.0; Win64; x64)":              "Windows",
		"Microsoft-WebDAV-MiniRedir/10.0.19045":                  "Windows",
		"Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0)":           "Mac",
		"gvfs/1.48.2": "Linux",
		"":            "",
		"curl/8.0":    "",
	}
	for ua, want := range cases {
		if got := deviceKind(ua); got != want {
			t.Errorf("deviceKind(%q) = %q, want %q", ua, got, want)
		}
	}
}

func TestParseHex32(t *testing.T) {
	// /proc/net/route stores 192.168.0.1 as little-endian hex "0100A8C0".
	v, err := parseHex32("0100A8C0")
	if err != nil || v != 0x0100A8C0 {
		t.Fatalf("%x %v", v, err)
	}
	var b [4]byte
	binary.LittleEndian.PutUint32(b[:], v)
	if ip := net.IP(b[:]).String(); ip != "192.168.0.1" {
		t.Fatal(ip)
	}
	if _, err := parseHex32("zz"); err == nil {
		t.Fatal("bad hex accepted")
	}
}

func TestMainNetPrefersDefaultRoute(t *testing.T) {
	ifs := []netIface{
		{Name: "tailscale0", Kind: "tailscale", IP: "100.101.1.2", CIDR: "100.101.1.2/32"},
		{Name: "eth0", Kind: "ethernet", IP: "10.0.0.5", CIDR: "10.0.0.5/24"},
		{Name: "wlan0", Kind: "wifi", IP: "192.168.1.20", CIDR: "192.168.1.20/24"},
	}
	if m := mainNet(ifs, "wlan0", "192.168.1.1"); m == nil || m.Name != "wlan0" {
		t.Fatalf("by interface: %+v", m)
	}
	if m := mainNet(ifs, "", "10.0.0.1"); m == nil || m.Name != "eth0" {
		t.Fatalf("by gateway subnet: %+v", m)
	}
	if m := mainNet(ifs[:1], "", ""); m != nil {
		t.Fatalf("Tailscale alone is not a local network: %+v", m)
	}
}

func TestNoteClientRemembersUserAndDevice(t *testing.T) {
	s := &Server{}
	r := httptest.NewRequest("GET", "/api/me", nil)
	r.RemoteAddr = net.JoinHostPort("192.168.1.44", "51000")
	r.Header.Set("User-Agent", "Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X)")
	s.noteClient(r, "alex")
	c, ok := s.lan.clients["192.168.1.44"]
	if !ok || c.User != "alex" || c.Device != "iPhone" {
		t.Fatalf("%+v %v", c, ok)
	}
}
