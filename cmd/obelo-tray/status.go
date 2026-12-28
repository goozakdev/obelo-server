package main

import (
	"fmt"
	"strings"
	"unicode/utf16"
)

// maxNotifyIconTipUTF16 is the maximum number of UTF-16 code units that fit
// inside NOTIFYICONDATAW.szTip ([128]uint16) leaving room for the NUL
// terminator.
const maxNotifyIconTipUTF16 = 127

type serverState int

const (
	stateStarting serverState = iota
	stateRunning
	stateStopping
	stateStopped
	stateError
)

type trayStatus struct {
	state       serverState
	browserURL  string
	exitCode    int
	hasExitCode bool
	errMsg      string
}

// statusMenuLabel formats the disabled status line at the top of the tray
// context menu.
func statusMenuLabel(st trayStatus) string {
	switch st.state {
	case stateStarting:
		return "Starting..."
	case stateRunning:
		return fmt.Sprintf("Running (%s)", displayHostPort(st.browserURL))
	case stateStopping:
		return "Stopping..."
	case stateStopped:
		if st.hasExitCode {
			return fmt.Sprintf("Stopped (exit code %d)", st.exitCode)
		}
		return "Stopped"
	case stateError:
		msg := sanitizeSingleLine(st.errMsg)
		if msg == "" {
			return "Error"
		}
		return truncateUTF16("Error: "+msg, 96)
	default:
		return "Stopped"
	}
}

// trayTooltip formats the system tray hover tooltip, guaranteed to fit within
// NOTIFYICONDATAW.szTip (127 UTF-16 code units + NUL).
func trayTooltip(st trayStatus) string {
	return truncateUTF16("Obelo Server \u2014 "+statusMenuLabel(st), maxNotifyIconTipUTF16)
}

func sanitizeSingleLine(s string) string {
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	s = strings.ReplaceAll(s, "\r", " ")
	s = strings.ReplaceAll(s, "\t", " ")
	return strings.TrimSpace(s)
}

// truncateUTF16 truncates s so its UTF-16 encoding is at most maxUnits code
// units, appending "..." when truncated without splitting surrogate pairs.
func truncateUTF16(s string, maxUnits int) string {
	if maxUnits <= 0 {
		return ""
	}
	if len(utf16.Encode([]rune(s))) <= maxUnits {
		return s
	}
	const ellipsis = "..."
	if maxUnits <= len(ellipsis) {
		return ellipsis[:maxUnits]
	}
	budget := maxUnits - len(ellipsis)
	var b strings.Builder
	used := 0
	for _, r := range s {
		n := utf16.RuneLen(r)
		if n < 0 {
			n = 1
		}
		if used+n > budget {
			break
		}
		b.WriteRune(r)
		used += n
	}
	b.WriteString(ellipsis)
	return b.String()
}
