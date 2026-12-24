package logic

import (
	"errors"
	"os"
)

const consoleFileName = "console.log"

var errUnsafeConsoleFile = errors.New("控制台日志不是独立的普通文件或已被替换")

// Open only an existing log. The caller must truncate the verified handle,
// never reopen the pathname with O_TRUNC.
func openConsoleFile(gamePath string, writable bool) (*os.File, error) {
	root, err := os.OpenRoot(gamePath)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	before, err := root.Lstat(consoleFileName)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() {
		return nil, errUnsafeConsoleFile
	}
	flags := os.O_RDONLY
	if writable {
		flags = os.O_WRONLY
	}
	file, err := openConsoleEntry(root, flags)
	if err != nil {
		return nil, err
	}
	if !matchesConsoleEntry(root, file, before) {
		file.Close()
		return nil, errUnsafeConsoleFile
	}
	return file, nil
}

func sameConsoleFile(gamePath string, file *os.File) bool {
	root, err := os.OpenRoot(gamePath)
	if err != nil {
		return false
	}
	defer root.Close()
	return matchesConsoleEntry(root, file, nil)
}

// Compare file identity, not size or mtime: the server may be appending.
func matchesConsoleEntry(root *os.Root, file *os.File, before os.FileInfo) bool {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !consoleFileSingleLink(file, info) {
		return false
	}
	if before != nil && !os.SameFile(before, info) {
		return false
	}
	current, err := root.Lstat(consoleFileName)
	return err == nil && current.Mode().IsRegular() && os.SameFile(info, current)
}
