//go:build !windows && !linux

package logic

import (
	"context"
	"os"
)

func scanConsoleProcesses(context.Context, os.FileInfo) (bool, bool) {
	return false, false
}
