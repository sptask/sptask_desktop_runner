//go:build !windows

package serveraddr

import "os"

// StdinIsConsole reports whether stdin is a terminal a person can type into.
func StdinIsConsole() bool {
	info, err := os.Stdin.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}
