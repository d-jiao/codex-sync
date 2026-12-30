package main

import (
	"os"

	"golang.org/x/sys/windows"
)

// enableANSI makes the classic Windows console interpret color codes; without
// it they print as text. Output that is not a console fails GetConsoleMode and
// is left alone.
func enableANSI() {
	for _, f := range []*os.File{os.Stdout, os.Stderr} {
		h := windows.Handle(f.Fd())
		var mode uint32
		if windows.GetConsoleMode(h, &mode) == nil {
			_ = windows.SetConsoleMode(h, mode|windows.ENABLE_VIRTUAL_TERMINAL_PROCESSING)
		}
	}
}
