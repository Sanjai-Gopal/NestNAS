package server

import (
	"bufio"
	"context"
	"encoding/binary"
	"net"
	"net/http"
	"os"
	"regexp"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Saransh-Jainbu/nestnas/internal/config"
)

// ---------- Network tab: which network this computer is on, and what else is on it ----------
//
// Everything here is read from the operating system (the neighbour/ARP table, routes, interface
// list) or from NestNAS's own request log. Nothing is sent outside the local network. A "scan"
// only makes a short connection attempt to each address of this computer's own private subnet,
// which makes the operating system learn which addresses answer.

type netState struct {
	mu       sync.Mutex
	clients  map[string]netClient // ip -> last NestNAS use
	names    map[string]nameEntry // ip -> reverse-DNS name cache
	scanning bool
	scanAt   time.Time
}

type netClient struct {
	User   string
	Device string // "iPhone", "Windows" ... from the browser or app that connected
	Seen   time.Time
}

type nameEntry struct {
	name string
	at   time.Time
}

type netIface struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // "wifi", "ethernet", "tailscale", "vpn", "other"
	IP   string `json:"ip"`
	CIDR string `json:"cidr"`
	MAC  string `json:"mac"`
}

type netDevice struct {
	IP       string `json:"ip"`
	MAC      string `json:"mac"`
	Name     string `json:"name"`
	Private  bool   `json:"private_mac"` // randomised address, typical of phones and laptops
	Gateway  bool   `json:"gateway"`
	This     bool   `json:"this"`
	User     string `json:"user"`     // NestNAS user seen from this address recently
	Device   string `json:"device"`   // what that user connected with
	LastSeen int64  `json:"last_use"` // unix seconds of the last NestNAS request from it
}

const clientMemory = 24 * time.Hour

// noteClient remembers which signed-in user used NestNAS from which address.
func (s *Server) noteClient(r *http.Request, user string) {
	ip := clientIP(r)
	if ip == "" {
		return
	}
	dev := deviceKind(r.UserAgent())
	s.lan.mu.Lock()
	defer s.lan.mu.Unlock()
	if s.lan.clients == nil {
		s.lan.clients = map[string]netClient{}
	}
	if len(s.lan.clients) > 512 { // forget the oldest when the list grows large
		cut := time.Now().Add(-time.Hour)
		for k, c := range s.lan.clients {
			if c.Seen.Before(cut) {
				delete(s.lan.clients, k)
			}
		}
	}
	s.lan.clients[ip] = netClient{User: user, Device: dev, Seen: time.Now()}
}

func deviceKind(ua string) string {
	l := strings.ToLower(ua)
	switch {
	case l == "":
		return ""
	case strings.Contains(l, "iphone"):
		return "iPhone"
	case strings.Contains(l, "ipad"):
		return "iPad"
	case strings.Contains(l, "android"):
		return "Android"
	case strings.Contains(l, "windows") || strings.Contains(l, "microsoft-webdav"):
		return "Windows"
	case strings.Contains(l, "mac os") || strings.Contains(l, "macintosh") || strings.Contains(l, "darwin"):
		return "Mac"
	case strings.Contains(l, "cros"):
		return "Chromebook"
	case strings.Contains(l, "linux") || strings.Contains(l, "gvfs"):
		return "Linux"
	}
	return ""
}

// ---------- this computer ----------

func ifaceKind(name string) string {
	n := strings.ToLower(name)
	switch {
	case strings.HasPrefix(n, "tailscale"):
		return "tailscale"
	case strings.HasPrefix(n, "wl") || strings.Contains(n, "wi-fi") || strings.Contains(n, "wifi") || strings.Contains(n, "wireless"):
		return "wifi"
	case strings.HasPrefix(n, "en") || strings.HasPrefix(n, "eth") || strings.Contains(n, "ethernet"):
		if runtime.GOOS == "linux" {
			if _, err := os.Stat("/sys/class/net/" + name + "/wireless"); err == nil {
				return "wifi"
			}
		}
		return "ethernet"
	case strings.HasPrefix(n, "tun") || strings.HasPrefix(n, "wg") || strings.HasPrefix(n, "utun") || strings.HasPrefix(n, "ppp"):
		return "vpn"
	}
	if runtime.GOOS == "linux" {
		if _, err := os.Stat("/sys/class/net/" + name + "/wireless"); err == nil {
			return "wifi"
		}
	}
	return "other"
}

var tailnet = mustCIDR("100.64.0.0/10")

func mustCIDR(s string) *net.IPNet {
	_, n, _ := net.ParseCIDR(s)
	return n
}

func localIfaces() []netIface {
	out := []netIface{}
	ifs, err := net.Interfaces()
	if err != nil {
		return out
	}
	for _, it := range ifs {
		if it.Flags&net.FlagUp == 0 || it.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, _ := it.Addrs()
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok || ipn.IP.To4() == nil {
				continue
			}
			kind := ifaceKind(it.Name)
			if tailnet.Contains(ipn.IP) {
				kind = "tailscale"
			}
			if strings.HasPrefix(it.Name, "docker") || strings.HasPrefix(it.Name, "br-") || strings.HasPrefix(it.Name, "veth") || strings.HasPrefix(it.Name, "virbr") {
				continue // container and VM bridges are not a network the user is on
			}
			out = append(out, netIface{Name: it.Name, Kind: kind, IP: ipn.IP.String(), CIDR: ipn.String(), MAC: it.HardwareAddr.String()})
		}
	}
	return out
}

// defaultGateway returns the router's address and the interface used to reach it.
func defaultGateway() (gw, iface string) {
	if b, err := os.ReadFile("/proc/net/route"); err == nil {
		sc := bufio.NewScanner(strings.NewReader(string(b)))
		best := -1
		for sc.Scan() {
			f := strings.Fields(sc.Text())
			if len(f) < 8 || f[1] != "00000000" || f[7] != "00000000" {
				continue
			}
			var g [4]byte
			v, err := parseHex32(f[2])
			if err != nil || v == 0 {
				continue
			}
			binary.LittleEndian.PutUint32(g[:], v)
			metric := atoiSafe(f[6])
			if best < 0 || metric < best {
				best, gw, iface = metric, net.IP(g[:]).String(), f[0]
			}
		}
		return gw, iface
	}
	switch runtime.GOOS {
	case "darwin":
		out, _ := run(3*time.Second, "route", "-n", "get", "default")
		for _, l := range strings.Split(out, "\n") {
			k, v, ok := strings.Cut(strings.TrimSpace(l), ":")
			if !ok {
				continue
			}
			switch k {
			case "gateway":
				gw = strings.TrimSpace(v)
			case "interface":
				iface = strings.TrimSpace(v)
			}
		}
	case "windows":
		out, _ := run(4*time.Second, "route", "print", "-4", "0.0.0.0")
		for _, l := range strings.Split(out, "\n") {
			f := strings.Fields(l)
			if len(f) >= 4 && f[0] == "0.0.0.0" && f[1] == "0.0.0.0" && net.ParseIP(f[2]) != nil {
				gw = f[2]
				iface = f[3] // the interface's own address; matched by IP below
				break
			}
		}
	}
	return gw, iface
}

func parseHex32(s string) (uint32, error) {
	var v uint32
	for _, c := range s {
		v <<= 4
		switch {
		case c >= '0' && c <= '9':
			v |= uint32(c - '0')
		case c >= 'a' && c <= 'f':
			v |= uint32(c-'a') + 10
		case c >= 'A' && c <= 'F':
			v |= uint32(c-'A') + 10
		default:
			return 0, os.ErrInvalid
		}
	}
	return v, nil
}

func atoiSafe(s string) int {
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	return n
}

// wifiName returns the name of the Wi-Fi network, when the system will tell us.
func wifiName(iface string) string {
	switch runtime.GOOS {
	case "linux":
		if out, err := run(2*time.Second, "iwgetid", "-r"); err == nil && out != "" {
			return out
		}
		if out, err := run(3*time.Second, "nmcli", "-t", "-f", "ACTIVE,SSID", "dev", "wifi"); err == nil {
			for _, l := range strings.Split(out, "\n") {
				if strings.HasPrefix(l, "yes:") {
					return strings.ReplaceAll(l[4:], `\:`, ":")
				}
			}
		}
	case "darwin":
		dev := iface
		if dev == "" {
			dev = "en0"
		}
		if out, err := run(3*time.Second, "networksetup", "-getairportnetwork", dev); err == nil {
			if _, v, ok := strings.Cut(out, ": "); ok && !strings.Contains(out, "not associated") {
				return strings.TrimSpace(v)
			}
		}
	case "windows":
		if out, err := run(4*time.Second, "netsh", "wlan", "show", "interfaces"); err == nil {
			for _, l := range strings.Split(out, "\n") {
				k, v, ok := strings.Cut(l, ":")
				if ok && strings.TrimSpace(k) == "SSID" {
					return strings.TrimSpace(v)
				}
			}
		}
	}
	return ""
}

// ---------- other devices ----------

var (
	ipRe  = regexp.MustCompile(`\b(\d{1,3}(?:\.\d{1,3}){3})\b`)
	macRe = regexp.MustCompile(`(?i)\b([0-9a-f]{1,2}(?:[:-][0-9a-f]{1,2}){5})\b`)
)

// neighbours reads the operating system's table of devices it has recently talked to on the
// local network (IP address -> hardware address).
func neighbours() map[string]string {
	out := map[string]string{}
	if b, err := os.ReadFile("/proc/net/arp"); err == nil {
		for i, l := range strings.Split(string(b), "\n") {
			f := strings.Fields(l)
			if i == 0 || len(f) < 4 || f[2] == "0x0" || f[3] == "00:00:00:00:00:00" {
				continue
			}
			out[f[0]] = strings.ToLower(f[3])
		}
		return out
	}
	text, err := run(5*time.Second, "arp", "-a")
	if err != nil {
		return out
	}
	for _, l := range strings.Split(text, "\n") {
		ip, mac := ipRe.FindString(l), macRe.FindString(l)
		if ip == "" || mac == "" || strings.Contains(strings.ToLower(l), "incomplete") {
			continue
		}
		mac = normMAC(mac)
		if mac == "ff:ff:ff:ff:ff:ff" || strings.HasPrefix(mac, "01:00:5e") || mac == "00:00:00:00:00:00" {
			continue // broadcast and multicast entries
		}
		out[ip] = mac
	}
	return out
}

func normMAC(m string) string {
	parts := strings.FieldsFunc(strings.ToLower(m), func(r rune) bool { return r == ':' || r == '-' })
	for i, p := range parts {
		if len(p) == 1 {
			parts[i] = "0" + p
		}
	}
	return strings.Join(parts, ":")
}

// privateMAC reports a randomised ("private") hardware address: phones and laptops use them
// for privacy, so the device is usually a phone, tablet or laptop.
func privateMAC(mac string) bool {
	hw, err := net.ParseMAC(mac)
	return err == nil && len(hw) > 0 && hw[0]&0x02 != 0
}

// lookupNames finds names for addresses (reverse DNS from the router), with a short timeout and
// a 10-minute cache.
func (s *Server) lookupNames(ips []string) map[string]string {
	res := map[string]string{}
	var todo []string
	s.lan.mu.Lock()
	if s.lan.names == nil {
		s.lan.names = map[string]nameEntry{}
	}
	for _, ip := range ips {
		if e, ok := s.lan.names[ip]; ok && time.Since(e.at) < 10*time.Minute {
			res[ip] = e.name
		} else {
			todo = append(todo, ip)
		}
	}
	s.lan.mu.Unlock()
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 16)
	for _, ip := range todo {
		wg.Add(1)
		go func(ip string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
			defer cancel()
			name := ""
			if names, err := net.DefaultResolver.LookupAddr(ctx, ip); err == nil && len(names) > 0 {
				name = strings.TrimSuffix(names[0], ".")
				if name == "_gateway" || name == "_outbound" { // placeholder names from systemd-resolved
					name = ""
				}
				for _, suf := range []string{".local", ".lan", ".home", ".localdomain", ".home.arpa"} {
					name = strings.TrimSuffix(name, suf)
				}
			}
			mu.Lock()
			res[ip] = name
			mu.Unlock()
		}(ip)
	}
	wg.Wait()
	s.lan.mu.Lock()
	for ip, n := range res {
		s.lan.names[ip] = nameEntry{name: n, at: time.Now()}
	}
	s.lan.mu.Unlock()
	return res
}

// mainNet picks the network the user is on: the interface that holds the default route, or the
// first private (non-Tailscale) address.
func mainNet(ifs []netIface, gwIface, gw string) *netIface {
	for i := range ifs {
		if ifs[i].Name == gwIface || ifs[i].IP == gwIface {
			return &ifs[i]
		}
	}
	g := net.ParseIP(gw)
	for i := range ifs {
		if _, n, err := net.ParseCIDR(ifs[i].CIDR); err == nil && g != nil && n.Contains(g) {
			return &ifs[i]
		}
	}
	for i := range ifs {
		if ifs[i].Kind != "tailscale" && ifs[i].Kind != "vpn" && net.ParseIP(ifs[i].IP).IsPrivate() {
			return &ifs[i]
		}
	}
	return nil
}

func (s *Server) network(w http.ResponseWriter, r *http.Request, u config.User) {
	ifs := localIfaces()
	gw, gwIface := defaultGateway()
	main := mainNet(ifs, gwIface, gw)
	hn, _ := os.Hostname()
	info := map[string]interface{}{"hostname": hn, "interfaces": ifs, "gateway": gw, "remote": remoteStatus()}
	var subnet *net.IPNet
	thisIPs := map[string]bool{}
	for _, it := range ifs {
		thisIPs[it.IP] = true
	}
	if main != nil {
		info["main"] = main
		if main.Kind == "wifi" {
			info["wifi"] = wifiName(main.Name)
		}
		_, subnet, _ = net.ParseCIDR(main.CIDR)
	}
	neigh := neighbours()
	devs := []netDevice{}
	ips := []string{}
	s.lan.mu.Lock()
	clients := map[string]netClient{}
	for ip, c := range s.lan.clients {
		if time.Since(c.Seen) < clientMemory {
			clients[ip] = c
		}
	}
	scanning, scanAt := s.lan.scanning, s.lan.scanAt
	s.lan.mu.Unlock()
	add := func(ip, mac string) {
		p := net.ParseIP(ip)
		if p == nil || p.To4() == nil {
			return
		}
		if subnet != nil && !subnet.Contains(p) && !tailnet.Contains(p) {
			return // other networks (e.g. container bridges) are not shown
		}
		d := netDevice{IP: ip, MAC: mac, Private: mac != "" && privateMAC(mac), Gateway: ip == gw, This: thisIPs[ip]}
		if c, ok := clients[ip]; ok {
			d.User, d.Device, d.LastSeen = c.User, c.Device, c.Seen.Unix()
		}
		devs = append(devs, d)
		ips = append(ips, ip)
	}
	seen := map[string]bool{}
	if main != nil {
		add(main.IP, main.MAC)
		seen[main.IP] = true
	}
	for ip, mac := range neigh {
		if !seen[ip] {
			seen[ip] = true
			add(ip, mac)
		}
	}
	for ip := range clients { // devices using NestNAS, e.g. over Tailscale, even if not in the table
		if !seen[ip] && ip != "127.0.0.1" && ip != "::1" {
			seen[ip] = true
			add(ip, "")
		}
	}
	names := s.lookupNames(ips)
	for i := range devs {
		devs[i].Name = names[devs[i].IP]
		if devs[i].This && devs[i].Name == "" {
			devs[i].Name = hn
		}
	}
	sort.Slice(devs, func(i, j int) bool {
		a, b := devs[i], devs[j]
		if a.This != b.This {
			return a.This
		}
		if a.Gateway != b.Gateway {
			return a.Gateway
		}
		return ipLess(a.IP, b.IP)
	})
	info["devices"] = devs
	info["scanning"] = scanning
	if !scanAt.IsZero() {
		info["scanned_at"] = scanAt.Unix()
	}
	info["can_scan"] = subnet != nil && subnet.IP.IsPrivate()
	jsonOut(w, 200, info)
}

func ipLess(a, b string) bool {
	x, y := net.ParseIP(a).To4(), net.ParseIP(b).To4()
	if x == nil || y == nil {
		return a < b
	}
	return binary.BigEndian.Uint32(x) < binary.BigEndian.Uint32(y)
}

// networkScan makes one short connection attempt to every address of this computer's own
// private subnet (at most 1024 addresses), so the system's neighbour table fills in with every
// device that is switched on. It runs in the background; the tab polls /api/network.
func (s *Server) networkScan(w http.ResponseWriter, r *http.Request, u config.User) {
	if r.Method != http.MethodPost {
		jerr(w, 405, "use POST")
		return
	}
	ifs := localIfaces()
	gw, gwIface := defaultGateway()
	main := mainNet(ifs, gwIface, gw)
	if main == nil {
		jerr(w, 400, "This computer isn't connected to a local network.")
		return
	}
	ip, subnet, err := net.ParseCIDR(main.CIDR)
	if err != nil || !ip.IsPrivate() {
		jerr(w, 400, "Only home and office networks can be checked.")
		return
	}
	ones, bits := subnet.Mask.Size()
	if bits-ones > 10 { // bigger than 1024 addresses: check the 256 around this computer
		subnet = &net.IPNet{IP: ip.Mask(net.CIDRMask(24, 32)), Mask: net.CIDRMask(24, 32)}
	}
	s.lan.mu.Lock()
	if s.lan.scanning || time.Since(s.lan.scanAt) < 10*time.Second {
		s.lan.mu.Unlock()
		jsonOut(w, 200, map[string]bool{"scanning": true})
		return
	}
	s.lan.scanning = true
	s.lan.mu.Unlock()
	go func() {
		probeSubnet(subnet, ip)
		s.lan.mu.Lock()
		s.lan.scanning, s.lan.scanAt = false, time.Now()
		s.lan.mu.Unlock()
	}()
	jsonOut(w, 200, map[string]bool{"scanning": true})
}

func probeSubnet(n *net.IPNet, self net.IP) {
	base := binary.BigEndian.Uint32(n.IP.To4())
	ones, _ := n.Mask.Size()
	count := uint32(1) << uint(32-ones)
	sem := make(chan struct{}, 64)
	var wg sync.WaitGroup
	for i := uint32(1); i+1 < count; i++ { // skip the network and broadcast addresses
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], base+i)
		target := net.IP(b[:])
		if target.Equal(self) {
			continue
		}
		wg.Add(1)
		sem <- struct{}{}
		go func(addr string) {
			defer wg.Done()
			defer func() { <-sem }()
			// Any reply (even "refused") or none at all is fine: the attempt alone makes the
			// system look the address up on the local network.
			if c, err := net.DialTimeout("tcp", net.JoinHostPort(addr, "80"), 700*time.Millisecond); err == nil {
				_ = c.Close()
			}
		}(target.String())
	}
	wg.Wait()
	time.Sleep(300 * time.Millisecond)
}
