package logic

import (
	"os"

	"golang.org/x/sys/windows"
)

func openConsoleEntry(root *os.Root, name string, flags int) (*os.File, error) {
	return root.OpenFile(name, flags|windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
}

func consoleFileSingleLink(file *os.File, _ os.FileInfo) bool {
	conn, err := file.SyscallConn()
	if err != nil {
		return false
	}
	var info windows.ByHandleFileInformation
	var statErr error
	err = conn.Control(func(fd uintptr) {
		statErr = windows.GetFileInformationByHandle(windows.Handle(fd), &info)
	})
	return err == nil && statErr == nil && info.NumberOfLinks == 1 &&
		info.FileAttributes&windows.FILE_ATTRIBUTE_REPARSE_POINT == 0
}
