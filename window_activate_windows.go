//go:build windows

package main

import (
	"syscall"

	"github.com/wailsapp/wails/v3/pkg/application"
)

var (
	user32DLL                    = syscall.NewLazyDLL("user32.dll")
	kernel32DLL                  = syscall.NewLazyDLL("kernel32.dll")
	procAllowSetForegroundWindow = user32DLL.NewProc("AllowSetForegroundWindow")
	procSetForegroundWindow      = user32DLL.NewProc("SetForegroundWindow")
	procGetForegroundWindow      = user32DLL.NewProc("GetForegroundWindow")
	procGetWindowThreadProcessId = user32DLL.NewProc("GetWindowThreadProcessId")
	procBringWindowToTop         = user32DLL.NewProc("BringWindowToTop")
	procAttachThreadInput        = user32DLL.NewProc("AttachThreadInput")
	procGetCurrentThreadId       = kernel32DLL.NewProc("GetCurrentThreadId")
)

const asfwAny = ^uintptr(0)

// allowSecondInstanceForeground lets a secondary launch pass foreground focus permission to the existing process.
func allowSecondInstanceForeground() {
	_, _, _ = procAllowSetForegroundWindow.Call(asfwAny)
}

// raiseWindowPlatform brings win's HWND to the foreground without altering its maximized or normal size.
func raiseWindowPlatform(win *application.WebviewWindow) {
	if win == nil {
		return
	}

	application.InvokeSync(func() {
		hwnd := uintptr(win.NativeWindow())
		if hwnd == 0 {
			return
		}

		_, _, _ = procSetForegroundWindow.Call(hwnd)
		fg, _, _ := procGetForegroundWindow.Call()
		if fg == hwnd {
			return
		}

		var fgThread uintptr
		if fg != 0 {
			fgThread, _, _ = procGetWindowThreadProcessId.Call(fg, 0)
		}
		curThread, _, _ := procGetCurrentThreadId.Call()

		if fgThread != 0 && fgThread != curThread {
			ret, _, _ := procAttachThreadInput.Call(curThread, fgThread, 1)
			attached := ret != 0
			_, _, _ = procBringWindowToTop.Call(hwnd)
			_, _, _ = procSetForegroundWindow.Call(hwnd)
			if attached {
				_, _, _ = procAttachThreadInput.Call(curThread, fgThread, 0)
			}
			return
		}

		_, _, _ = procBringWindowToTop.Call(hwnd)
		_, _, _ = procSetForegroundWindow.Call(hwnd)
	})
}
