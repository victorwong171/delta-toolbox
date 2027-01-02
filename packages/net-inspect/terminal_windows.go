//go:build windows

package main

import (
	"os"
	"syscall"
)

func fileIsTerminal(f *os.File) bool {
	var mode uint32
	err := syscall.GetConsoleMode(syscall.Handle(f.Fd()), &mode)
	return err == nil
}
