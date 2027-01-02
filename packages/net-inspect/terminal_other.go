//go:build !linux && !darwin && !windows

package main

import "os"

func fileIsTerminal(f *os.File) bool {
	return false
}
