package logic

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

func scanConsoleProcesses(ctx context.Context, game os.FileInfo) (bool, bool) {
	// The manager container mounts the host's procfs read-only. Native
	// installations see the game process through their own /proc.
	proc := "/host/proc"
	if _, err := os.Stat(proc); err != nil {
		proc = "/proc"
	}
	return scanConsoleProcFS(ctx, proc, game)
}

func scanConsoleProcFS(ctx context.Context, proc string, game os.FileInfo) (enabled, known bool) {
	entries, err := os.ReadDir(proc)
	if err != nil {
		return false, false
	}
	matched := false
	for _, entry := range entries {
		if ctx.Err() != nil {
			return false, false
		}
		if _, err := strconv.ParseUint(entry.Name(), 10, 32); err != nil {
			continue
		}
		base := filepath.Join(proc, entry.Name())
		exe, err := os.Readlink(filepath.Join(base, "exe"))
		if err != nil || filepath.Base(exe) != "srcds_linux" {
			continue
		}
		// Follow procfs' cwd directly into the game's mount namespace.
		// The same volume may have different path names in each container.
		dir, err := os.Stat(filepath.Join(base, "cwd", "left4dead2"))
		if err != nil || !os.SameFile(dir, game) {
			continue
		}
		if matched {
			// One plugin response cannot identify a shared log's writers.
			return false, true
		}
		matched = true
		enabled, known = readConsoleCmdline(filepath.Join(base, "cmdline"))
	}
	return enabled, known
}

func readConsoleCmdline(path string) (bool, bool) {
	f, err := os.Open(path)
	if err != nil {
		return false, false
	}
	defer f.Close()
	const limit = 64 << 10
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit || !bytes.HasSuffix(data, []byte{0}) {
		return false, false
	}
	return consoleProcessArgs(strings.Split(string(data[:len(data)-1]), "\x00"))
}
