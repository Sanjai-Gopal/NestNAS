//go:build windows

package main

import (
	"os"
	"sync"
	"syscall"
	"unsafe"
)

// The Win32 menu bar has no dark mode of its own and stays light even when the title bar is
// dark. Dark-themed Windows apps (Notepad++, etc.) paint it themselves through the
// undocumented-but-stable WM_UAHDRAWMENU / WM_UAHDRAWMENUITEM messages; this does the same,
// so the whole window frame is dark whether Windows is set to light or dark mode.
// The drop-down menus are darkened through uxtheme's app mode (Windows 10 1903+).

// Frame colours (match the dashboard's dark theme).
var (
	frameBg    = rgb(10, 14, 19)
	frameHover = rgb(30, 40, 52)
	frameText  = rgb(230, 233, 239)
)

func rgb(r, g, b uint8) uintptr { return uintptr(r) | uintptr(g)<<8 | uintptr(b)<<16 }

var (
	gdi32    = syscall.NewLazyDLL("gdi32.dll")
	kernel32 = syscall.NewLazyDLL("kernel32.dll")

	procGetMenu          = user32.NewProc("GetMenu")
	procGetMenuBarInfo   = user32.NewProc("GetMenuBarInfo")
	procGetMenuString    = user32.NewProc("GetMenuStringW")
	procGetWindowRect    = user32.NewProc("GetWindowRect")
	procGetClientRect    = user32.NewProc("GetClientRect")
	procMapWindowPoints  = user32.NewProc("MapWindowPoints")
	procGetWindowDC      = user32.NewProc("GetWindowDC")
	procReleaseDC        = user32.NewProc("ReleaseDC")
	procFillRect         = user32.NewProc("FillRect")
	procDrawText         = user32.NewProc("DrawTextW")
	procSetWindowLongPtr = user32.NewProc("SetWindowLongPtrW")
	procCallWindowProc   = user32.NewProc("CallWindowProcW")
	procSetWindowPos     = user32.NewProc("SetWindowPos")
	procDrawMenuBar      = user32.NewProc("DrawMenuBar")
	procCreateSolidBrush = gdi32.NewProc("CreateSolidBrush")
	procSetTextColor     = gdi32.NewProc("SetTextColor")
	procSetBkMode        = gdi32.NewProc("SetBkMode")
	procLoadLibrary      = kernel32.NewProc("LoadLibraryW")
	procGetProcAddress   = kernel32.NewProc("GetProcAddress")
)

const (
	wmNCPaint          = 0x0085
	wmNCActivate       = 0x0086
	wmNCDestroy        = 0x0082
	wmUAHDrawMenu      = 0x0091
	wmUAHDrawMenuItem  = 0x0092
	gwlpWndProc        = ^uintptr(3) // GWLP_WNDPROC == -4
	objidMenu          = ^uintptr(2) // OBJID_MENU == -3
	odsSelected        = 0x0001
	odsHotlight        = 0x0040
	odsNoAccel         = 0x0100
	dtCenter           = 0x1 | 0x4 | 0x20 // DT_CENTER | DT_VCENTER | DT_SINGLELINE
	dtHidePrefix       = 0x00100000
	mfByPosition       = 0x0400
	bkTransparent      = 1
	swpRefreshFrame    = 0x1 | 0x2 | 0x4 | 0x10 | 0x20 // NOSIZE|NOMOVE|NOZORDER|NOACTIVATE|FRAMECHANGED
	appModeForceDark   = 2
	ordSetPreferredApp = 135
	ordFlushMenuThemes = 136
)

type rect struct{ Left, Top, Right, Bottom int32 }

type menuBarInfo struct {
	Size     uint32
	Bar      rect
	Menu     uintptr
	MenuWnd  uintptr
	Flags    uint32
	_padding uint32
}

// uahMenu and uahDrawMenuItem mirror the (undocumented) structs passed with the UAH messages.
type uahMenu struct {
	Menu  uintptr
	DC    uintptr
	Flags uint32
}

type drawItemStruct struct {
	CtlType, CtlID, ItemID, ItemAction, ItemState uint32
	Item                                          uintptr
	DC                                            uintptr
	Rect                                          rect
	ItemData                                      uintptr
}

type uahDrawMenuItem struct {
	Draw     drawItemStruct
	Menu     uahMenu
	Position int32
}

var (
	subMu      sync.Mutex
	oldProcs   = map[uintptr]uintptr{}
	brushBg    uintptr
	brushHover uintptr
	menuProc   = syscall.NewCallback(darkMenuProc)
)

// darkAppMode asks uxtheme to draw this process's drop-down menus dark. It must run before
// any window or menu is created; it does nothing on Windows versions without it.
func darkAppMode() {
	name, _ := syscall.UTF16PtrFromString("uxtheme.dll")
	ux, _, _ := procLoadLibrary.Call(uintptr(unsafe.Pointer(name)))
	if ux == 0 {
		return
	}
	if p, _, _ := procGetProcAddress.Call(ux, ordSetPreferredApp); p != 0 {
		syscall.SyscallN(p, appModeForceDark)
	}
	if p, _, _ := procGetProcAddress.Call(ux, ordFlushMenuThemes); p != 0 {
		syscall.SyscallN(p)
	}
}

// darkMenuBar repaints the menu bar of every top-level window of this process that has one.
func darkMenuBar() {
	subMu.Lock()
	if brushBg == 0 {
		brushBg, _, _ = procCreateSolidBrush.Call(frameBg)
		brushHover, _, _ = procCreateSolidBrush.Call(frameHover)
	}
	subMu.Unlock()
	pid := uint32(os.Getpid())
	procEnumWindows.Call(syscall.NewCallback(func(hwnd, _ uintptr) uintptr {
		var owner uint32
		procGetWindowThreadProcessID.Call(hwnd, uintptr(unsafe.Pointer(&owner)))
		if owner != pid {
			return 1
		}
		if m, _, _ := procGetMenu.Call(hwnd); m == 0 {
			return 1
		}
		subMu.Lock()
		_, done := oldProcs[hwnd]
		if !done {
			old, _, _ := procSetWindowLongPtr.Call(hwnd, gwlpWndProc, menuProc)
			oldProcs[hwnd] = old
		}
		subMu.Unlock()
		procDrawMenuBar.Call(hwnd)
		procSetWindowPos.Call(hwnd, 0, 0, 0, 0, 0, swpRefreshFrame)
		return 1
	}), 0)
}

func darkMenuProc(hwnd, msg, wp, lp uintptr) uintptr {
	subMu.Lock()
	old := oldProcs[hwnd]
	subMu.Unlock()
	switch msg {
	case wmUAHDrawMenu:
		um := *(**uahMenu)(unsafe.Pointer(&lp)) // lp points to a struct owned by Windows
		var mbi menuBarInfo
		mbi.Size = uint32(unsafe.Sizeof(mbi))
		procGetMenuBarInfo.Call(hwnd, objidMenu, 0, uintptr(unsafe.Pointer(&mbi)))
		var wr rect
		procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
		r := mbi.Bar
		r.Left, r.Right = r.Left-wr.Left, r.Right-wr.Left
		r.Top, r.Bottom = r.Top-wr.Top, r.Bottom-wr.Top
		procFillRect.Call(um.DC, uintptr(unsafe.Pointer(&r)), brushBg)
		return 1
	case wmUAHDrawMenuItem:
		it := *(**uahDrawMenuItem)(unsafe.Pointer(&lp))
		var buf [256]uint16
		n, _, _ := procGetMenuString.Call(it.Menu.Menu, uintptr(it.Position), uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)), mfByPosition)
		bg := brushBg
		if it.Draw.ItemState&(odsSelected|odsHotlight) != 0 {
			bg = brushHover
		}
		procFillRect.Call(it.Draw.DC, uintptr(unsafe.Pointer(&it.Draw.Rect)), bg)
		flags := uintptr(dtCenter)
		if it.Draw.ItemState&odsNoAccel != 0 {
			flags |= dtHidePrefix
		}
		procSetBkMode.Call(it.Draw.DC, bkTransparent)
		procSetTextColor.Call(it.Draw.DC, frameText)
		procDrawText.Call(it.Draw.DC, uintptr(unsafe.Pointer(&buf[0])), n, uintptr(unsafe.Pointer(&it.Draw.Rect)), flags)
		return 1
	case wmNCPaint, wmNCActivate:
		res, _, _ := procCallWindowProc.Call(old, hwnd, msg, wp, lp)
		coverMenuLine(hwnd)
		return res
	case wmNCDestroy:
		subMu.Lock()
		delete(oldProcs, hwnd)
		subMu.Unlock()
		procSetWindowLongPtr.Call(hwnd, gwlpWndProc, old)
	}
	res, _, _ := procCallWindowProc.Call(old, hwnd, msg, wp, lp)
	return res
}

// coverMenuLine paints over the light 1-pixel line Windows draws under the menu bar.
func coverMenuLine(hwnd uintptr) {
	var cr, wr rect
	procGetClientRect.Call(hwnd, uintptr(unsafe.Pointer(&cr)))
	procMapWindowPoints.Call(hwnd, 0, uintptr(unsafe.Pointer(&cr)), 2)
	procGetWindowRect.Call(hwnd, uintptr(unsafe.Pointer(&wr)))
	line := rect{cr.Left - wr.Left, cr.Top - wr.Top - 1, cr.Right - wr.Left, cr.Top - wr.Top}
	dc, _, _ := procGetWindowDC.Call(hwnd)
	if dc == 0 {
		return
	}
	procFillRect.Call(dc, uintptr(unsafe.Pointer(&line)), brushBg)
	procReleaseDC.Call(hwnd, dc)
}
