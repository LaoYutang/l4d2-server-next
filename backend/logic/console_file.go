package logic

import (
	"errors"
	"os"
)

const (
	consoleFileName  = "console.log"
	consoleProbeDir  = "addons/sourcemod/data"
	consoleProbeName = "l4d2_manager_condebug.txt"
	consoleProbePath = consoleProbeDir + "/" + consoleProbeName
)

var errUnsafeConsoleFile = errors.New("控制台日志或检测文件不是独立的普通文件或已被替换")

// Open only an existing log. The caller must truncate the verified handle,
// never reopen the pathname with O_TRUNC.
func openConsoleFile(gamePath string, writable bool) (*os.File, error) {
	root, err := os.OpenRoot(gamePath)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	return openVerifiedConsoleEntry(root, consoleFileName, writable)
}

func openConsoleMarker(gamePath string) (*os.File, error) {
	game, err := os.OpenRoot(gamePath)
	if err != nil {
		return nil, err
	}
	defer game.Close()
	data, err := game.OpenRoot(consoleProbeDir)
	if err != nil {
		return nil, err
	}
	defer data.Close()
	return openVerifiedConsoleEntry(data, consoleProbeName, false)
}

func openVerifiedConsoleEntry(root *os.Root, name string, writable bool) (*os.File, error) {
	// The platform open must receive one fixed leaf, never a relative path.
	if name != consoleFileName && (name != consoleProbeName || writable) {
		return nil, errUnsafeConsoleFile
	}
	before, err := root.Lstat(name)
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
	file, err := openConsoleEntry(root, name, flags)
	if err != nil {
		return nil, err
	}
	if !matchesConsoleEntry(root, name, file, before) {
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
	return matchesConsoleEntry(root, consoleFileName, file, nil)
}

// Compare file identity, not size or mtime: the server may be appending.
func matchesConsoleEntry(root *os.Root, name string, file *os.File, before os.FileInfo) bool {
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() || !consoleFileSingleLink(file, info) {
		return false
	}
	if before != nil && !os.SameFile(before, info) {
		return false
	}
	current, err := root.Lstat(name)
	return err == nil && current.Mode().IsRegular() && os.SameFile(info, current)
}
