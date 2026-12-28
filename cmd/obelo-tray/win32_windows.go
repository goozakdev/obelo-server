//go:build windows

package main

import (
	"errors"
	"fmt"
	"runtime"
	"unicode/utf16"
	"unsafe"

	"github.com/goozakdev/obelo-server/cmd/obelo-tray/internal/winres"
	"golang.org/x/sys/windows"
)

var (
	user32DLL   = windows.NewLazySystemDLL("user32.dll")
	shell32DLL  = windows.NewLazySystemDLL("shell32.dll")
	kernel32DLL = windows.NewLazySystemDLL("kernel32.dll")

	procRegisterClassExW            = user32DLL.NewProc("RegisterClassExW")
	procCreateWindowExW             = user32DLL.NewProc("CreateWindowExW")
	procDefWindowProcW              = user32DLL.NewProc("DefWindowProcW")
	procDestroyWindow               = user32DLL.NewProc("DestroyWindow")
	procPostQuitMessage             = user32DLL.NewProc("PostQuitMessage")
	procGetMessageW                 = user32DLL.NewProc("GetMessageW")
	procTranslateMessage            = user32DLL.NewProc("TranslateMessage")
	procDispatchMessageW            = user32DLL.NewProc("DispatchMessageW")
	procPostMessageW                = user32DLL.NewProc("PostMessageW")
	procRegisterWindowMessageW      = user32DLL.NewProc("RegisterWindowMessageW")
	procCreatePopupMenu             = user32DLL.NewProc("CreatePopupMenu")
	procAppendMenuW                 = user32DLL.NewProc("AppendMenuW")
	procSetMenuDefaultItem          = user32DLL.NewProc("SetMenuDefaultItem")
	procTrackPopupMenu              = user32DLL.NewProc("TrackPopupMenu")
	procDestroyMenu                 = user32DLL.NewProc("DestroyMenu")
	procSetForegroundWindow         = user32DLL.NewProc("SetForegroundWindow")
	procGetCursorPos                = user32DLL.NewProc("GetCursorPos")
	procGetSystemMetrics            = user32DLL.NewProc("GetSystemMetrics")
	procLoadIconW                   = user32DLL.NewProc("LoadIconW")
	procDestroyIcon                 = user32DLL.NewProc("DestroyIcon")
	procLookupIconIdFromDirectoryEx = user32DLL.NewProc("LookupIconIdFromDirectoryEx")
	procCreateIconFromResourceEx    = user32DLL.NewProc("CreateIconFromResourceEx")

	procShellNotifyIconW = shell32DLL.NewProc("Shell_NotifyIconW")
	procGetModuleHandleW = kernel32DLL.NewProc("GetModuleHandleW")
)

const (
	wmNull            = 0x0000
	wmDestroy         = 0x0002
	wmQueryEndSession = 0x0011
	wmEndSession      = 0x0016
	wmContextMenu     = 0x007B
	wmLButtonUp       = 0x0202
	wmLButtonDblClk   = 0x0203
	wmRButtonUp       = 0x0205
	wmApp             = 0x8000

	nimAdd    = 0x00000000
	nimModify = 0x00000001
	nimDelete = 0x00000002

	nifMessage = 0x00000001
	nifIcon    = 0x00000002
	nifTip     = 0x00000004

	mfString    = 0x00000000
	mfGrayed    = 0x00000001
	mfDisabled  = 0x00000002
	mfChecked   = 0x00000008
	mfSeparator = 0x00000800

	tpmRightButton = 0x0002
	tpmNonotify    = 0x0080
	tpmReturnCmd   = 0x0100

	smCXSmIcon = 49
	smCYSmIcon = 50

	lrDefaultColor = 0x00000000
	idiApplication = 32512
	iconResVersion = 0x00030000
)

type wndClassExW struct {
	cbSize        uint32
	style         uint32
	lpfnWndProc   uintptr
	cbClsExtra    int32
	cbWndExtra    int32
	hInstance     windows.Handle
	hIcon         windows.Handle
	hCursor       windows.Handle
	hbrBackground windows.Handle
	lpszMenuName  *uint16
	lpszClassName *uint16
	hIconSm       windows.Handle
}

type winPoint struct {
	x int32
	y int32
}

type winMsg struct {
	hwnd    windows.Handle
	message uint32
	wParam  uintptr
	lParam  uintptr
	time    uint32
	pt      winPoint
}

type notifyIconDataW struct {
	cbSize           uint32
	hWnd             windows.Handle
	uID              uint32
	uFlags           uint32
	uCallbackMessage uint32
	hIcon            windows.Handle
	szTip            [128]uint16
	dwState          uint32
	dwStateMask      uint32
	szInfo           [256]uint16
	uVersion         uint32
	szInfoTitle      [64]uint16
	dwInfoFlags      uint32
	guidItem         windows.GUID
	hBalloonIcon     windows.Handle
}

func getModuleHandle() windows.Handle {
	r0, _, _ := procGetModuleHandleW.Call(0)
	return windows.Handle(r0)
}

func registerWindowMessage(name string) uint32 {
	p, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0
	}
	r0, _, _ := procRegisterWindowMessageW.Call(uintptr(unsafe.Pointer(p)))
	return uint32(r0)
}

func copyUTF16Tip(dst []uint16, s string) {
	if len(dst) == 0 {
		return
	}
	units := utf16.Encode([]rune(s))
	n := len(units)
	if n >= len(dst) {
		n = len(dst) - 1
	}
	copy(dst[:n], units[:n])
	dst[n] = 0
}

// loadTrayIconFromICO constructs a DPI-scaled Win32 HICON from embedded .ico
// bytes using LookupIconIdFromDirectoryEx + CreateIconFromResourceEx, falling
// back to the standard IDI_APPLICATION system icon if decoding ever fails.
func loadTrayIconFromICO(icoData []byte) (hIcon windows.Handle, owned bool) {
	cx := getSystemMetric(smCXSmIcon, 16)
	cy := getSystemMetric(smCYSmIcon, 16)

	if entries, err := winres.ParseICO(icoData); err == nil {
		if grpDir, err := winres.BuildGroupIconDir(entries, 1); err == nil && len(grpDir) > 0 {
			id, _, _ := procLookupIconIdFromDirectoryEx.Call(
				uintptr(unsafe.Pointer(&grpDir[0])),
				1, // fIcon = TRUE
				uintptr(cx),
				uintptr(cy),
				lrDefaultColor,
			)
			runtime.KeepAlive(grpDir)

			idx := int(int32(id)) - 1
			if idx >= 0 && idx < len(entries) && len(entries[idx].Data) > 0 {
				img := entries[idx].Data
				r0, _, _ := procCreateIconFromResourceEx.Call(
					uintptr(unsafe.Pointer(&img[0])),
					uintptr(len(img)),
					1, // fIcon = TRUE
					iconResVersion,
					uintptr(cx),
					uintptr(cy),
					lrDefaultColor,
				)
				runtime.KeepAlive(img)
				if r0 != 0 {
					return windows.Handle(r0), true
				}
			}
		}
	}

	r0, _, _ := procLoadIconW.Call(0, uintptr(idiApplication))
	return windows.Handle(r0), false
}

func getSystemMetric(index int, fallback int32) int32 {
	r0, _, _ := procGetSystemMetrics.Call(uintptr(index))
	v := int32(r0)
	if v <= 0 {
		return fallback
	}
	return v
}

func destroyIcon(hIcon windows.Handle) {
	if hIcon != 0 {
		_, _, _ = procDestroyIcon.Call(uintptr(hIcon))
	}
}

// openShellTarget opens a URL or filesystem path using the Windows Shell
// ("open" verb via ShellExecuteW).
func openShellTarget(target string) error {
	verbPtr, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	targetPtr, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	if err := windows.ShellExecute(0, verbPtr, targetPtr, nil, nil, windows.SW_SHOWNORMAL); err != nil {
		return fmt.Errorf("ShellExecute(%q): %w", target, err)
	}
	return nil
}

// acquireSingletonMutex acquires the named per-user mutex. When another
// obelo-tray.exe instance already holds the mutex, it closes the duplicate
// handle and returns (0, true, nil).
func acquireSingletonMutex(name string) (windows.Handle, bool, error) {
	namePtr, err := windows.UTF16PtrFromString(name)
	if err != nil {
		return 0, false, err
	}
	h, err := windows.CreateMutex(nil, false, namePtr)
	if err != nil {
		if errors.Is(err, windows.ERROR_ALREADY_EXISTS) {
			if h != 0 {
				_ = windows.CloseHandle(h)
			}
			return 0, true, nil
		}
		return 0, false, err
	}
	return h, false, nil
}

// createKillOnCloseJob creates a Windows Job Object configured with
// JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE so Windows automatically terminates any
// assigned child obelo.exe if obelo-tray.exe ever terminates unexpectedly.
func createKillOnCloseJob() (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, fmt.Errorf("CreateJobObject: %w", err)
	}

	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE
	_, err = windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)),
		uint32(unsafe.Sizeof(info)),
	)
	if err != nil {
		_ = windows.CloseHandle(job)
		return 0, fmt.Errorf("SetInformationJobObject: %w", err)
	}
	return job, nil
}

// assignPIDToJob attaches a running child process to job.
func assignPIDToJob(job windows.Handle, pid int) error {
	if job == 0 || pid <= 0 {
		return nil
	}
	proc, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, uint32(pid))
	if err != nil {
		return fmt.Errorf("OpenProcess(%d): %w", pid, err)
	}
	defer func() { _ = windows.CloseHandle(proc) }()

	if err := windows.AssignProcessToJobObject(job, proc); err != nil {
		return fmt.Errorf("AssignProcessToJobObject(%d): %w", pid, err)
	}
	return nil
}
