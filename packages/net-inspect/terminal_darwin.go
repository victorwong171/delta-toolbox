//go:build darwin

package main

import (
	"os"
	"syscall"
	"unsafe"
)

func fileIsTerminal(f *os.File) bool {
	var termios syscall.Termios
	_, _, err := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TIOCGETA), uintptr(unsafe.Pointer(&termios))) //nolint:gosec // local Termios for TIOCGETA
	return err == 0
}
