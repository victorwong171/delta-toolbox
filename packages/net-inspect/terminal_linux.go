//go:build linux

package main

import (
	"os"
	"syscall"
	"unsafe"
)

func fileIsTerminal(f *os.File) bool {
	var termios syscall.Termios
	_, _, err := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), uintptr(syscall.TCGETS), uintptr(unsafe.Pointer(&termios)))
	return err == 0
}
