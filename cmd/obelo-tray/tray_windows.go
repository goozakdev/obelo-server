//go:build windows

package main

import (
	"fmt"
	"io"
	"log"
	"runtime"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"github.com/goozakdev/obelo-server/packaging/assets"
	"golang.org/x/sys/windows"
)

const (
	trayWindowClassName = "ObeloTrayWindowClass"
	trayWindowTitle     = "Obelo Media Server"
	trayIconUID         = 1

	wmAppTrayIcon      = wmApp + 1
	wmAppStatusChanged = wmApp + 2
	wmAppFinishQuit    = wmApp + 3

	menuIDStatus       = 1000
	menuIDOpenObelo    = 1001
	menuIDOpenFolder   = 1002
	menuIDStartAtLogin = 1003
	menuIDRestart      = 1004
	menuIDQuit         = 1005

	leftClickDebounce = 500 * time.Millisecond
)

var (
	activeTrayMu  sync.Mutex
	activeTrayApp *trayApp
	trayWndProcCB = syscall.NewCallback(trayWndProc)
)

type trayApp struct {
	paths      trayPaths
	exePath    string
	supervisor *serverSupervisor

	hwnd              windows.Handle
	hIcon             windows.Handle
	ownsIcon          bool
	iconAdded         bool
	taskbarCreatedMsg uint32

	quitting      atomic.Bool
	lastOpenClick time.Time
}

func runTrayApp(paths trayPaths, exePath string, logWriter io.Writer) error {
	// Win32 windows and message loops have strict OS thread affinity.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	app := &trayApp{
		paths:             paths,
		exePath:           exePath,
		taskbarCreatedMsg: registerWindowMessage("TaskbarCreated"),
	}
	app.supervisor = newServerSupervisor(paths, logWriter, func(_ trayStatus) {
		if app.hwnd != 0 {
			_, _, _ = procPostMessageW.Call(uintptr(app.hwnd), wmAppStatusChanged, 0, 0)
		}
	})

	activeTrayMu.Lock()
	activeTrayApp = app
	activeTrayMu.Unlock()
	defer func() {
		activeTrayMu.Lock()
		if activeTrayApp == app {
			activeTrayApp = nil
		}
		activeTrayMu.Unlock()
	}()

	hInst := getModuleHandle()
	app.hIcon, app.ownsIcon = loadTrayIconFromICO(assets.WindowsICO)
	defer func() {
		if app.ownsIcon && app.hIcon != 0 {
			destroyIcon(app.hIcon)
			app.hIcon = 0
		}
	}()

	classNamePtr, err := windows.UTF16PtrFromString(trayWindowClassName)
	if err != nil {
		return err
	}
	titlePtr, err := windows.UTF16PtrFromString(trayWindowTitle)
	if err != nil {
		return err
	}

	wc := wndClassExW{
		cbSize:        uint32(unsafe.Sizeof(wndClassExW{})),
		lpfnWndProc:   trayWndProcCB,
		hInstance:     hInst,
		hIcon:         app.hIcon,
		hIconSm:       app.hIcon,
		lpszClassName: classNamePtr,
	}
	if atom, _, regErr := procRegisterClassExW.Call(uintptr(unsafe.Pointer(&wc))); atom == 0 {
		return fmt.Errorf("RegisterClassExW: %w", regErr)
	}

	// Regular hidden top-level window (NOT HWND_MESSAGE) so it receives
	// WM_QUERYENDSESSION, WM_ENDSESSION, and broadcast TaskbarCreated messages.
	hwnd, _, createErr := procCreateWindowExW.Call(
		0,
		uintptr(unsafe.Pointer(classNamePtr)),
		uintptr(unsafe.Pointer(titlePtr)),
		0,
		0, 0, 0, 0,
		0, // no parent (top-level)
		0,
		uintptr(hInst),
		0,
	)
	if hwnd == 0 {
		return fmt.Errorf("CreateWindowExW: %w", createErr)
	}
	app.hwnd = windows.Handle(hwnd)

	if !app.addTrayIcon() {
		log.Printf("obelo-tray: warning: initial Shell_NotifyIconW(NIM_ADD) failed; will retry on TaskbarCreated")
	}

	// Launch obelo.exe asynchronously after the window and tray icon exist so
	// status transitions immediately reflect in the tooltip and menu.
	go func() {
		_ = app.supervisor.Start()
	}()

	var msg winMsg
	for {
		ret, _, _ := procGetMessageW.Call(uintptr(unsafe.Pointer(&msg)), 0, 0, 0)
		if int32(ret) <= 0 {
			break
		}
		_, _, _ = procTranslateMessage.Call(uintptr(unsafe.Pointer(&msg)))
		_, _, _ = procDispatchMessageW.Call(uintptr(unsafe.Pointer(&msg)))
	}

	app.removeTrayIcon()
	app.supervisor.Close()
	return nil
}

func trayWndProc(hwnd windows.Handle, msg uint32, wParam, lParam uintptr) uintptr {
	activeTrayMu.Lock()
	app := activeTrayApp
	activeTrayMu.Unlock()

	if app != nil {
		if app.taskbarCreatedMsg != 0 && msg == app.taskbarCreatedMsg {
			app.iconAdded = false
			app.addTrayIcon()
			return 0
		}

		switch msg {
		case wmAppTrayIcon:
			event := uint32(lParam & 0xFFFF)
			switch event {
			case wmLButtonUp, wmLButtonDblClk:
				app.openBrowserDebounced()
			case wmRButtonUp, wmContextMenu:
				app.showContextMenu()
			}
			return 0

		case wmAppStatusChanged:
			app.updateTrayTooltip()
			return 0

		case wmAppFinishQuit:
			app.removeTrayIcon()
			if app.hwnd != 0 {
				_, _, _ = procDestroyWindow.Call(uintptr(app.hwnd))
			}
			return 0

		case wmQueryEndSession:
			// Allow Windows logout / shutdown; perform graceful drain in WM_ENDSESSION.
			return 1

		case wmEndSession:
			if wParam != 0 {
				log.Printf("obelo-tray: Windows session ending; stopping obelo.exe gracefully")
				app.quitting.Store(true)
				app.supervisor.Close()
				app.removeTrayIcon()
			}
			return 0

		case wmDestroy:
			app.removeTrayIcon()
			_, _, _ = procPostQuitMessage.Call(0)
			return 0
		}
	}

	r0, _, _ := procDefWindowProcW.Call(uintptr(hwnd), uintptr(msg), wParam, lParam)
	return r0
}

func (a *trayApp) addTrayIcon() bool {
	if a.hwnd == 0 {
		return false
	}
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = a.hwnd
	nid.uID = trayIconUID
	nid.uFlags = nifMessage | nifIcon | nifTip
	nid.uCallbackMessage = wmAppTrayIcon
	nid.hIcon = a.hIcon
	copyUTF16Tip(nid.szTip[:], trayTooltip(a.supervisor.Status()))

	r0, _, _ := procShellNotifyIconW.Call(nimAdd, uintptr(unsafe.Pointer(&nid)))
	a.iconAdded = r0 != 0
	return a.iconAdded
}

func (a *trayApp) updateTrayTooltip() {
	if a.hwnd == 0 {
		return
	}
	if !a.iconAdded {
		a.addTrayIcon()
		return
	}
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = a.hwnd
	nid.uID = trayIconUID
	nid.uFlags = nifTip
	copyUTF16Tip(nid.szTip[:], trayTooltip(a.supervisor.Status()))

	_, _, _ = procShellNotifyIconW.Call(nimModify, uintptr(unsafe.Pointer(&nid)))
}

func (a *trayApp) removeTrayIcon() {
	if a.hwnd == 0 || !a.iconAdded {
		return
	}
	var nid notifyIconDataW
	nid.cbSize = uint32(unsafe.Sizeof(nid))
	nid.hWnd = a.hwnd
	nid.uID = trayIconUID
	_, _, _ = procShellNotifyIconW.Call(nimDelete, uintptr(unsafe.Pointer(&nid)))
	a.iconAdded = false
}

func (a *trayApp) openBrowserDebounced() {
	now := time.Now()
	if now.Sub(a.lastOpenClick) < leftClickDebounce {
		return
	}
	a.lastOpenClick = now
	a.openBrowser()
}

func (a *trayApp) openBrowser() {
	target := resolveBrowserURL(a.paths)
	if err := openShellTarget(target); err != nil {
		log.Printf("obelo-tray: failed to open browser URL %q: %v", target, err)
	}
}

func (a *trayApp) openDataFolder() {
	if err := openShellTarget(a.paths.baseDir); err != nil {
		log.Printf("obelo-tray: failed to open data folder %q: %v", a.paths.baseDir, err)
	}
}

func (a *trayApp) showContextMenu() {
	hMenuRaw, _, _ := procCreatePopupMenu.Call()
	if hMenuRaw == 0 {
		return
	}
	hMenu := windows.Handle(hMenuRaw)
	defer func() { _, _, _ = procDestroyMenu.Call(uintptr(hMenu)) }()

	st := a.supervisor.Status()
	startAtLogin := isStartAtLoginEnabled(a.exePath)
	isQuitting := a.quitting.Load()

	appendMenuString(hMenu, mfString|mfDisabled|mfGrayed, menuIDStatus, statusMenuLabel(st))
	appendMenuSeparator(hMenu)
	appendMenuString(hMenu, mfString, menuIDOpenObelo, "Open Obelo")
	_, _, _ = procSetMenuDefaultItem.Call(uintptr(hMenu), menuIDOpenObelo, 0)
	appendMenuString(hMenu, mfString, menuIDOpenFolder, "Open Data/Logs Folder")
	appendMenuSeparator(hMenu)

	loginFlags := uintptr(mfString)
	if startAtLogin {
		loginFlags |= mfChecked
	}
	appendMenuString(hMenu, loginFlags, menuIDStartAtLogin, "Start at Login")

	restartFlags := uintptr(mfString)
	if isQuitting || st.state == stateStopping {
		restartFlags |= mfDisabled | mfGrayed
	}
	appendMenuString(hMenu, restartFlags, menuIDRestart, "Restart Server")
	appendMenuSeparator(hMenu)

	quitFlags := uintptr(mfString)
	if isQuitting {
		quitFlags |= mfDisabled | mfGrayed
	}
	appendMenuString(hMenu, quitFlags, menuIDQuit, "Quit")

	var pt winPoint
	_, _, _ = procGetCursorPos.Call(uintptr(unsafe.Pointer(&pt)))

	// Required Win32 tray menu idiom (KB135788): bring our hidden window to the
	// foreground before TrackPopupMenu and post WM_NULL afterward so clicking
	// outside the menu always dismisses it cleanly.
	_, _, _ = procSetForegroundWindow.Call(uintptr(a.hwnd))
	cmdID, _, _ := procTrackPopupMenu.Call(
		uintptr(hMenu),
		tpmRightButton|tpmNonotify|tpmReturnCmd,
		uintptr(pt.x),
		uintptr(pt.y),
		0,
		uintptr(a.hwnd),
		0,
	)
	_, _, _ = procPostMessageW.Call(uintptr(a.hwnd), wmNull, 0, 0)

	switch uint32(cmdID) {
	case menuIDOpenObelo:
		a.openBrowser()
	case menuIDOpenFolder:
		a.openDataFolder()
	case menuIDStartAtLogin:
		if err := setStartAtLogin(a.exePath, !startAtLogin); err != nil {
			log.Printf("obelo-tray: failed to update Start at Login registry value: %v", err)
		}
	case menuIDRestart:
		if !a.quitting.Load() {
			go func() {
				_ = a.supervisor.Restart()
			}()
		}
	case menuIDQuit:
		if a.quitting.CompareAndSwap(false, true) {
			go func() {
				a.supervisor.Stop()
				if a.hwnd != 0 {
					_, _, _ = procPostMessageW.Call(uintptr(a.hwnd), wmAppFinishQuit, 0, 0)
				}
			}()
		}
	}
}

func appendMenuString(hMenu windows.Handle, flags, id uintptr, label string) {
	ptr, err := windows.UTF16PtrFromString(label)
	if err != nil {
		return
	}
	_, _, _ = procAppendMenuW.Call(uintptr(hMenu), flags, id, uintptr(unsafe.Pointer(ptr)))
}

func appendMenuSeparator(hMenu windows.Handle) {
	_, _, _ = procAppendMenuW.Call(uintptr(hMenu), mfSeparator, 0, 0)
}
