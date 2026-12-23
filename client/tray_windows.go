//go:build windows

package main

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

const (
	wmApp            = 0x8000
	wmTrayCallback   = wmApp + 1
	wmTrayUpdate     = wmApp + 2
	wmTrayQuit       = wmApp + 3
	wmNull           = 0x0000
	wmDestroy        = 0x0002
	wmLButtonUp      = 0x0202
	wmLButtonDblClk  = 0x0203
	wmRButtonUp      = 0x0205
	wmContextMenu    = 0x007B

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfGrayed    = 0x00000001
	mfDisabled  = 0x00000002
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmNoNotify    = 0x0080
	tpmReturnCmd   = 0x0100

	lrDefaultColor = 0x00000000

	cmdToggleWindow  = 1001
	cmdStatus        = 1002
	cmdToggleMute    = 1003
	cmdTogglePreview = 1004
	cmdStopStreaming = 1005
	cmdStopWatching  = 1006
	cmdQuit          = 1007
)

var (
	user32   = windows.NewLazySystemDLL("user32.dll")
	shell32  = windows.NewLazySystemDLL("shell32.dll")
	kernel32 = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW          = user32.NewProc("RegisterClassExW")
	procCreateWindowExW           = user32.NewProc("CreateWindowExW")
	procDefWindowProcW            = user32.NewProc("DefWindowProcW")
	procDestroyWindow             = user32.NewProc("DestroyWindow")
	procGetMessageW               = user32.NewProc("GetMessageW")
	procTranslateMessage          = user32.NewProc("TranslateMessage")
	procDispatchMessageW          = user32.NewProc("DispatchMessageW")
	procPostMessageW              = user32.NewProc("PostMessageW")
	procPostQuitMessage           = user32.NewProc("PostQuitMessage")
	procRegisterWindowMessageW    = user32.NewProc("RegisterWindowMessageW")
	procCreateIconFromResourceEx  = user32.NewProc("CreateIconFromResourceEx")
	procDestroyIcon               = user32.NewProc("DestroyIcon")
	procCreatePopupMenu           = user32.NewProc("CreatePopupMenu")
	procAppendMenuW               = user32.NewProc("AppendMenuW")
	procSetMenuDefaultItem        = user32.NewProc("SetMenuDefaultItem")
	procTrackPopupMenuEx          = user32.NewProc("TrackPopupMenuEx")
	procDestroyMenu               = user32.NewProc("DestroyMenu")
	procGetCursorPos              = user32.NewProc("GetCursorPos")
	procSetForegroundWindow       = user32.NewProc("SetForegroundWindow")
	procShellNotifyIconW          = shell32.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW          = kernel32.NewProc("GetModuleHandleW")
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     uintptr
	hIcon         uintptr
	hCursor       uintptr
	hbrBackground uintptr
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       uintptr
}

type point struct {
	X int32
	Y int32
}

type winMsg struct {
	HWnd    uintptr
	Message uint32
	WParam  uintptr
	LParam  uintptr
	Time    uint32
	Pt      point
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             uintptr
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            uintptr
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         [16]byte
	hBalloonIcon     uintptr
}

type trayController struct {
	app *App

	mu               sync.Mutex
	hwnd             uintptr
	state            TrayState
	windowVisible    bool
	stopped          bool
	iconIdle         uintptr
	iconLive         uintptr
	wmTaskbarCreated uint32
}

var (
	activeTrayMu sync.RWMutex
	activeTray   *trayController
)

func newTrayController(app *App) *trayController {
	return &trayController{
		app:           app,
		windowVisible: true,
	}
}

func (t *trayController) Enabled() bool { return true }

func (t *trayController) Start() {
	activeTrayMu.Lock()
	activeTray = t
	activeTrayMu.Unlock()

	go t.runLoop()
}

func (t *trayController) Update(state TrayState, windowVisible bool) {
	t.mu.Lock()
	t.state = state
	t.windowVisible = windowVisible
	hwnd := t.hwnd
	stopped := t.stopped
	t.mu.Unlock()

	if hwnd != 0 && !stopped {
		procPostMessageW.Call(hwnd, wmTrayUpdate, 0, 0)
	}
}

func (t *trayController) Stop() {
	t.mu.Lock()
	if t.stopped {
		t.mu.Unlock()
		return
	}
	t.stopped = true
	hwnd := t.hwnd
	t.mu.Unlock()

	if hwnd != 0 {
		procPostMessageW.Call(hwnd, wmTrayQuit, 0, 0)
	}
}

func (t *trayController) runLoop() {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	hInstance, _, _ := procGetModuleHandleW.Call(0)
	className, _ := syscall.UTF16PtrFromString("StreamBuddyTrayWindow")
	taskbarMsgName, _ := syscall.UTF16PtrFromString("TaskbarCreated")
	tbMsg, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(taskbarMsgName)))

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   syscall.NewCallback(trayWndProc),
		hInstance:     hInstance,
		lpszClassName: className,
	}
	procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc)))

	hwnd, _, _ := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(className)),
		uintptr(unsafe.Pointer(className)),
		0,
		0, 0, 0, 0,
		0, 0, hInstance, 0,
	)
	if hwnd == 0 {
		return
	}

	iconIdle := createHIconFromPNG(buildTrayIconPNG(false))
	iconLive := createHIconFromPNG(buildTrayIconPNG(true))

	t.mu.Lock()
	t.hwnd = hwnd
	t.iconIdle = iconIdle
	t.iconLive = iconLive
	t.wmTaskbarCreated = uint32(tbMsg)
	stopped := t.stopped
	t.mu.Unlock()

	if stopped {
		t.cleanupWindow(hwnd)
		return
	}

	t.applyIcon(nimAdd)

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}
}

func createHIconFromPNG(pngBytes []byte) uintptr {
	if len(pngBytes) == 0 {
		return 0
	}
	hIcon, _, _ := procCreateIconFromResourceEx.Call(
		uintptr(unsafe.Pointer(&pngBytes[0])),
		uintptr(len(pngBytes)),
		1,          // TRUE = icon
		0x00030000, // standard Win32 icon version
		32,
		32,
		lrDefaultColor,
	)
	return hIcon
}

func (t *trayController) applyIcon(action uint32) {
	t.mu.Lock()
	hwnd := t.hwnd
	state := t.state
	icon := t.iconIdle
	if state.Streaming && t.iconLive != 0 {
		icon = t.iconLive
	}
	t.mu.Unlock()

	if hwnd == 0 {
		return
	}

	nid := notifyIconDataW{
		cbSize:           uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:             hwnd,
		uID:              1,
		uFlags:           nifMessage | nifIcon | nifTip,
		uCallbackMessage: wmTrayCallback,
		hIcon:            icon,
	}
	setUTF16Fixed(&nid.szTip, formatTooltip(state))
	procShellNotifyIconW.Call(uintptr(action), uintptr(unsafe.Pointer(&nid)))
}

func (t *trayController) removeIcon() {
	t.mu.Lock()
	hwnd := t.hwnd
	t.mu.Unlock()
	if hwnd == 0 {
		return
	}
	nid := notifyIconDataW{
		cbSize: uint32(unsafe.Sizeof(notifyIconDataW{})),
		hWnd:   hwnd,
		uID:    1,
	}
	procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
}

func (t *trayController) cleanupWindow(hwnd uintptr) {
	t.removeIcon()

	t.mu.Lock()
	idle := t.iconIdle
	live := t.iconLive
	t.iconIdle = 0
	t.iconLive = 0
	t.hwnd = 0
	t.mu.Unlock()

	if idle != 0 {
		procDestroyIcon.Call(idle)
	}
	if live != 0 {
		procDestroyIcon.Call(live)
	}
	if hwnd != 0 {
		procDestroyWindow.Call(hwnd)
	}
}

func (t *trayController) showContextMenu(hwnd uintptr) {
	t.mu.Lock()
	state := t.state
	visible := t.windowVisible
	t.mu.Unlock()

	hMenu, _, _ := procCreatePopupMenu.Call()
	if hMenu == 0 {
		return
	}
	defer procDestroyMenu.Call(hMenu)

	windowLabel := "Show StreamBuddy"
	if visible {
		windowLabel = "Hide to Tray"
	}
	appendMenuItem(hMenu, mfString, cmdToggleWindow, windowLabel)
	procSetMenuDefaultItem.Call(hMenu, cmdToggleWindow, 0)

	appendMenuSeparator(hMenu)
	appendMenuItem(hMenu, mfString|mfDisabled|mfGrayed, cmdStatus, formatMenuStatus(state))

	if state.Streaming {
		if state.HasAudio {
			muteLabel := "Mute Stream Audio"
			if state.AudioMuted {
				muteLabel = "Unmute Stream Audio"
			}
			appendMenuItem(hMenu, mfString, cmdToggleMute, muteLabel)
		}
		previewLabel := "Hide Local Preview"
		if state.PreviewHidden {
			previewLabel = "Show Local Preview"
		}
		appendMenuItem(hMenu, mfString, cmdTogglePreview, previewLabel)
		appendMenuItem(hMenu, mfString, cmdStopStreaming, "Stop Streaming")
	}

	if state.Watching {
		appendMenuItem(hMenu, mfString, cmdStopWatching, "Stop Watching")
	}

	appendMenuSeparator(hMenu)
	appendMenuItem(hMenu, mfString, cmdQuit, "Quit StreamBuddy")

	var pt point
	procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))
	procSetForegroundWindow.Call(hwnd)

	cmd, _, _ := procTrackPopupMenuEx.Call(
		hMenu,
		tpmRightButton|tpmReturnCmd|tpmNoNotify,
		uintptr(pt.X),
		uintptr(pt.Y),
		hwnd,
		0,
	)
	procPostMessageW.Call(hwnd, wmNull, 0, 0)

	switch uint32(cmd) {
	case cmdToggleWindow:
		if visible {
			go t.app.HideToTray()
		} else {
			go t.app.ShowWindow()
		}
	case cmdToggleMute:
		go t.app.emitTrayAction("tray:toggle-mute")
	case cmdTogglePreview:
		go t.app.emitTrayAction("tray:toggle-preview")
	case cmdStopStreaming:
		go t.app.emitTrayAction("tray:stop-stream")
	case cmdStopWatching:
		go t.app.emitTrayAction("tray:stop-watching")
	case cmdQuit:
		go t.app.QuitApp()
	}
}

func appendMenuItem(hMenu uintptr, flags uint32, id uintptr, label string) {
	ptr, _ := syscall.UTF16PtrFromString(label)
	procAppendMenuW.Call(hMenu, uintptr(flags), id, uintptr(unsafe.Pointer(ptr)))
}

func appendMenuSeparator(hMenu uintptr) {
	procAppendMenuW.Call(hMenu, mfSeparator, 0, 0)
}

func trayWndProc(hwnd uintptr, msg uint32, wParam, lParam uintptr) uintptr {
	activeTrayMu.RLock()
	t := activeTray
	activeTrayMu.RUnlock()

	if t != nil {
		t.mu.Lock()
		tbMsg := t.wmTaskbarCreated
		t.mu.Unlock()

		if tbMsg != 0 && msg == tbMsg {
			t.applyIcon(nimAdd)
			return 0
		}

		switch msg {
		case wmTrayCallback:
			switch uint32(lParam) {
			case wmLButtonUp, wmLButtonDblClk:
				go t.app.ShowWindow()
			case wmRButtonUp, wmContextMenu:
				t.showContextMenu(hwnd)
			}
			return 0
		case wmTrayUpdate:
			t.applyIcon(nimModify)
			return 0
		case wmTrayQuit:
			t.cleanupWindow(hwnd)
			return 0
		case wmDestroy:
			procPostQuitMessage.Call(0)
			return 0
		}
	}

	ret, _, _ := procDefWindowProcW.Call(hwnd, uintptr(msg), wParam, lParam)
	return ret
}

func setUTF16Fixed(dst *[128]uint16, s string) {
	u, err := syscall.UTF16FromString(s)
	if err != nil {
		return
	}
	n := len(u)
	if n > len(dst) {
		n = len(dst)
		u[n-1] = 0
	}
	copy(dst[:], u[:n])
}

func formatTooltip(s TrayState) string {
	if s.Streaming {
		kind := "Desktop"
		if s.SourceType == "window" {
			kind = "Window"
		}
		muted := ""
		if s.HasAudio && s.AudioMuted {
			muted = " · Muted"
		}
		return fmt.Sprintf("StreamBuddy — LIVE (%s, %d watching%s)", kind, s.ViewerCount, muted)
	}
	if s.Watching {
		name := strings.TrimSpace(s.WatchingName)
		if name != "" {
			return fmt.Sprintf("StreamBuddy — Watching %s", name)
		}
		return "StreamBuddy — Watching stream"
	}
	if s.Connected {
		return "StreamBuddy — Connected (Idle)"
	}
	return "StreamBuddy — Not connected"
}

func formatMenuStatus(s TrayState) string {
	if s.Streaming {
		kind := "Desktop"
		if s.SourceType == "window" {
			kind = "Window"
		}
		title := strings.TrimSpace(s.StreamTitle)
		if r := []rune(title); len(r) > 24 {
			title = string(r[:24]) + "…"
		}
		if title != "" && !strings.EqualFold(title, kind) {
			return fmt.Sprintf("LIVE: %s (%s) · %d watching", kind, title, s.ViewerCount)
		}
		return fmt.Sprintf("LIVE: %s · %d watching", kind, s.ViewerCount)
	}
	if s.Watching {
		if name := strings.TrimSpace(s.WatchingName); name != "" {
			return fmt.Sprintf("Watching: %s", name)
		}
		return "Watching stream"
	}
	if s.Connected {
		return "Connected — Not streaming"
	}
	return "Not connected"
}
