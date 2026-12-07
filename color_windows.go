package main

import "golang.org/x/sys/windows"

// enableEscapes turns on ANSI escape handling in the Windows console and
// reports whether that worked.
func enableEscapes(fd int) bool {
	handle := windows.Handle(fd)
	var mode uint32
	if err := windows.GetConsoleMode(handle, &mode); err != nil {
		return false
	}
	return windows.SetConsoleMode(handle, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING) == nil
}
