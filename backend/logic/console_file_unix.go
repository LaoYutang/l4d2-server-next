//go:build unix

package logic

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func openConsoleEntry(root *os.Root, flags int) (*os.File, error) {
	// Root.OpenFile follows links within the root. Use a single openat so a
	// replacement symlink cannot redirect the open, or a FIFO block it.
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	fd, err := unix.Openat(int(dir.Fd()), consoleFileName, flags|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, &os.PathError{Op: "openat", Path: consoleFileName, Err: err}
	}
	return os.NewFile(uintptr(fd), consoleFileName), nil
}

func consoleFileSingleLink(_ *os.File, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}
