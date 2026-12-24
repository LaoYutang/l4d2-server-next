package logic

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"github.com/shirou/gopsutil/v3/process"
	"golang.org/x/sys/windows"
)

func scanConsoleProcesses(ctx context.Context, game os.FileInfo) (enabled, known bool) {
	// A single snapshot lets us avoid opening every process on the host.
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return false, false
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	matched := false
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		if ctx.Err() != nil {
			return false, false
		}
		if !strings.EqualFold(windows.UTF16ToString(entry.ExeFile[:]), "srcds.exe") {
			continue
		}
		p := &process.Process{Pid: int32(entry.ProcessID)}
		exe, err := p.ExeWithContext(ctx)
		if err != nil || !strings.EqualFold(filepath.Base(exe), "srcds.exe") {
			continue
		}
		dir, err := os.Stat(filepath.Join(filepath.Dir(exe), "left4dead2"))
		if err != nil || !os.SameFile(dir, game) {
			continue
		}
		if matched {
			// One plugin response cannot identify a shared log's writers.
			return false, true
		}
		matched = true
		line, err := p.CmdlineWithContext(ctx)
		if err != nil {
			continue
		}
		// gopsutil's CmdlineSlice splits on spaces, including inside quotes.
		argv, err := windows.DecomposeCommandLine(line)
		if err != nil {
			continue
		}
		enabled, known = consoleProcessArgs(argv)
	}
	if err != windows.ERROR_NO_MORE_FILES || ctx.Err() != nil {
		return false, false
	}
	return enabled, known
}
