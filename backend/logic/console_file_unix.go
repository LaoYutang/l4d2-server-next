//go:build unix

package logic

import (
	"os"
	"syscall"

	"golang.org/x/sys/unix"
)

func openConsoleEntry(root *os.Root, name string, flags int) (*os.File, error) {
	// Root.OpenFile follows links within the root. Use a single openat so a
	// replacement symlink cannot redirect the open, or a FIFO block it.
	dir, err := root.Open(".")
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	fd, err := unix.Openat(int(dir.Fd()), name, flags|unix.O_CLOEXEC|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_NOCTTY, 0)
	if err != nil {
		return nil, &os.PathError{Op: "openat", Path: name, Err: err}
	}
	return os.NewFile(uintptr(fd), name), nil
}

func consoleFileSingleLink(_ *os.File, info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Nlink == 1
}
