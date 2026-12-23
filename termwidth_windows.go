//go:build windows

package main

// ioctlTerminalWidth non è implementato su Windows: si ricade su COLUMNS/80.
func ioctlTerminalWidth() int {
	return 0
}
