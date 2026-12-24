//go:build windows

package main

import (
	"errors"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	user32               = windows.NewLazySystemDLL("user32.dll")
	procFindWindowExW    = user32.NewProc("FindWindowExW")
	procShellNotifyIconW = windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
)

// notifyIconData is the Win32 NOTIFYICONDATAW structure.
type notifyIconData struct {
	Size                       uint32
	Wnd                        windows.HWND
	ID, Flags, CallbackMessage uint32
	Icon                       windows.Handle
	Tip                        [128]uint16
	State, StateMask           uint32
	Info                       [256]uint16
	Timeout                    uint32
	InfoTitle                  [64]uint16
	InfoFlags                  uint32
	GUIDItem                   windows.GUID
	BalloonIcon                windows.Handle
}

// The systray library shows its icon with this window class and icon ID. It
// offers no notifications, so notify adds one to that same icon.
const (
	systrayWindowClass = "SystrayClass"
	systrayIconID      = 100
)

// notify shows a Windows notification from the tray icon.
func notify(title, text string) error {
	const (
		nimModify   = 1
		nifInfo     = 0x10
		niifWarning = 2
	)
	wnd, err := systrayWindow()
	if err != nil {
		return err
	}
	data := notifyIconData{Wnd: wnd, ID: systrayIconID, Flags: nifInfo, InfoFlags: niifWarning}
	data.Size = uint32(unsafe.Sizeof(data))
	copyUTF16(data.InfoTitle[:], title)
	copyUTF16(data.Info[:], text)
	if ok, _, err := procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&data))); ok == 0 {
		return err
	}
	return nil
}

// systrayWindow finds this process's tray window. Other programs may use the
// same library, and so the same class name.
func systrayWindow() (windows.HWND, error) {
	class, err := windows.UTF16PtrFromString(systrayWindowClass)
	if err != nil {
		return 0, err
	}
	var wnd uintptr
	for {
		wnd, _, _ = procFindWindowExW.Call(0, wnd, uintptr(unsafe.Pointer(class)), 0)
		if wnd == 0 {
			return 0, errors.New("tray window not found")
		}
		var pid uint32
		if _, err := windows.GetWindowThreadProcessId(windows.HWND(wnd), &pid); err == nil && pid == windows.GetCurrentProcessId() {
			return windows.HWND(wnd), nil
		}
	}
}

// copyUTF16 copies s into dst, cut to fit with its terminating NUL.
func copyUTF16(dst []uint16, s string) {
	encoded, err := windows.UTF16FromString(s)
	if err != nil {
		return
	}
	copy(dst[:len(dst)-1], encoded)
}
