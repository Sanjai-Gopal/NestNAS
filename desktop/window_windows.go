//go:build windows

package main

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"os"
	"syscall"
	"unsafe"
)

// A plain `go build` embeds no Windows manifest, so Windows treats the window as an old,
// DPI-unaware app and stretches it on scaled displays (125%, 150%...): blurry and oversized.
// Declaring per-monitor DPI awareness before any window exists fixes that, and the window icon
// (title bar, taskbar, Alt+Tab) is set from the embedded PNG once the window is up.

var (
	user32                       = syscall.NewLazyDLL("user32.dll")
	procSetDpiAwarenessContext   = user32.NewProc("SetProcessDpiAwarenessContext")
	procSetProcessDPIAware       = user32.NewProc("SetProcessDPIAware")
	procCreateIconFromResourceEx = user32.NewProc("CreateIconFromResourceEx")
	procEnumWindows              = user32.NewProc("EnumWindows")
	procGetWindowThreadProcessID = user32.NewProc("GetWindowThreadProcessId")
	procSendMessage              = user32.NewProc("SendMessageW")
	procGetSystemMetrics         = user32.NewProc("GetSystemMetrics")
)

const (
	dpiPerMonitorAwareV2 = ^uintptr(3) // DPI_AWARENESS_CONTEXT_PER_MONITOR_AWARE_V2 == (HANDLE)-4
	wmSetIcon            = 0x0080
	iconSmall, iconBig   = 0, 1
	smCxIcon, smCxSmIcon = 11, 49
)

func init() {
	darkAppMode() // dark drop-down menus; must run before any window exists
	// Windows 10 1703+; older systems fall back to system-wide DPI awareness.
	if procSetDpiAwarenessContext.Find() == nil {
		if r, _, _ := procSetDpiAwarenessContext.Call(dpiPerMonitorAwareV2); r != 0 {
			return
		}
	}
	if procSetProcessDPIAware.Find() == nil {
		procSetProcessDPIAware.Call()
	}
}

// windowLooks is called once the page has loaded: icon and dark menu bar.
func windowLooks(icon []byte) {
	setWindowIcon(icon)
	darkMenuBar()
}

// setWindowIcon gives every top-level window of this process the NestNAS icon.
func setWindowIcon(pngData []byte) {
	src, err := png.Decode(bytes.NewReader(pngData))
	if err != nil {
		return
	}
	small := makeIcon(src, metric(smCxSmIcon, 16))
	big := makeIcon(src, metric(smCxIcon, 32))
	if small == 0 && big == 0 {
		return
	}
	pid := uint32(os.Getpid())
	cb := syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		var owner uint32
		procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&owner)))
		if owner == pid {
			if small != 0 {
				procSendMessage.Call(hwnd, wmSetIcon, iconSmall, small)
			}
			if big != 0 {
				procSendMessage.Call(hwnd, wmSetIcon, iconBig, big)
			}
		}
		return 1 // keep enumerating
	})
	procEnumWindows.Call(cb, 0)
}

func metric(index, fallback int) int {
	if v, _, _ := procGetSystemMetrics.Call(uintptr(index)); int(v) > 0 {
		return int(v)
	}
	return fallback
}

// makeIcon scales the image to size x size and turns it into an HICON (PNG-compressed icon data).
func makeIcon(src image.Image, size int) uintptr {
	var buf bytes.Buffer
	if err := png.Encode(&buf, scale(src, size)); err != nil {
		return 0
	}
	b := buf.Bytes()
	h, _, _ := procCreateIconFromResourceEx.Call(uintptr(unsafe.Pointer(&b[0])), uintptr(len(b)),
		1, 0x00030000, uintptr(size), uintptr(size), 0)
	return h
}

// scale resizes by averaging the source pixels that fall in each target pixel (fine for downscaling).
func scale(src image.Image, size int) image.Image {
	sb := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, size, size))
	for y := 0; y < size; y++ {
		y0, y1 := sb.Min.Y+y*sb.Dy()/size, sb.Min.Y+(y+1)*sb.Dy()/size
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < size; x++ {
			x0, x1 := sb.Min.X+x*sb.Dx()/size, sb.Min.X+(x+1)*sb.Dx()/size
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, bl, a, n uint64
			for sy := y0; sy < y1; sy++ {
				for sx := x0; sx < x1; sx++ {
					cr, cg, cb, ca := src.At(sx, sy).RGBA() // premultiplied
					r, g, bl, a, n = r+uint64(cr), g+uint64(cg), bl+uint64(cb), a+uint64(ca), n+1
				}
			}
			if a == 0 {
				continue
			}
			// back to straight alpha for NRGBA
			dst.SetNRGBA(x, y, color.NRGBA{
				R: uint8(r * 0xff / a), G: uint8(g * 0xff / a), B: uint8(bl * 0xff / a), A: uint8(a / n >> 8),
			})
		}
	}
	return dst
}
