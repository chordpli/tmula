//go:build !darwin && !linux

package main

import "os"

// terminalSize treats every output as a file: plain text, no colour, nothing
// overwritten in place.
func terminalSize(*os.File) (columns int, ok bool) { return 0, false }
