//go:build darwin || linux

package main

import (
	"os"
	"syscall"
	"unsafe"
)

// terminalSize reports whether f is a terminal and how many columns it has, 0 when
// it does not say.
func terminalSize(f *os.File) (columns int, ok bool) {
	var size struct{ rows, columns, xPixels, yPixels uint16 }
	_, _, errno := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), syscall.TIOCGWINSZ, uintptr(unsafe.Pointer(&size)))
	return int(size.columns), errno == 0
}
