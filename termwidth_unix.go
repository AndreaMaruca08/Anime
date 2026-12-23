//go:build !windows

package main

import (
	"os"
	"syscall"
	"unsafe"
)

// ioctlTerminalWidth restituisce il numero di colonne del terminale su cui
// scrive stdout, o 0 se non rilevabile (stdout non è un terminale).
func ioctlTerminalWidth() int {
	type winsize struct {
		Row, Col, Xpixel, Ypixel uint16
	}
	ws := &winsize{}
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, os.Stdout.Fd(),
		uintptr(syscall.TIOCGWINSZ), uintptr(unsafe.Pointer(ws)))
	if errno != 0 || ws.Col == 0 {
		return 0
	}
	return int(ws.Col)
}
