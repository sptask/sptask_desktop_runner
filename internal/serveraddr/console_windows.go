//go:build windows

package serveraddr

import (
	"os"

	"golang.org/x/sys/windows"
)

// StdinIsConsole reports whether stdin is a console a person can type into. NUL and pipes are
// not, though NUL looks like a character device.
func StdinIsConsole() bool {
	var mode uint32
	return windows.GetConsoleMode(windows.Handle(os.Stdin.Fd()), &mode) == nil
}
