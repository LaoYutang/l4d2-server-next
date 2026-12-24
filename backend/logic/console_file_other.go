//go:build !unix && !windows

package logic

import "os"

func openConsoleEntry(_ *os.Root, _ string, _ int) (*os.File, error) {
	return nil, errUnsafeConsoleFile
}

func consoleFileSingleLink(_ *os.File, _ os.FileInfo) bool { return false }
