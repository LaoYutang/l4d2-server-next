package logic

import (
	"os"
	"path/filepath"
	"testing"
)

func TestConsoleProcessProcFS(t *testing.T) {
	proc := t.TempDir()
	root := t.TempDir()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	add := func(pid, exe, cwd, cmdline string) string {
		t.Helper()
		dir := filepath.Join(proc, pid)
		must(os.Mkdir(dir, 0700))
		must(os.Symlink(filepath.Join(cwd, exe), filepath.Join(dir, "exe")))
		must(os.Symlink(cwd, filepath.Join(dir, "cwd")))
		path := filepath.Join(dir, "cmdline")
		must(os.WriteFile(path, []byte(cmdline), 0600))
		return path
	}
	gamePath := filepath.Join(root, "left4dead2")
	must(os.Mkdir(gamePath, 0700))
	game, err := os.Stat(gamePath)
	must(err)
	check := func(wantEnabled, wantKnown bool) {
		t.Helper()
		enabled, known := scanConsoleProcFS(t.Context(), proc, game)
		if enabled != wantEnabled || known != wantKnown {
			t.Fatalf("got (%t, %t), want (%t, %t)", enabled, known, wantEnabled, wantKnown)
		}
	}
	const disabled = "./srcds_linux\x00-game\x00left4dead2\x00"
	const enabled = disabled + "-condebug\x00"
	other := t.TempDir()
	must(os.Mkdir(filepath.Join(other, "left4dead2"), 0700))
	add("101", "srcds_linux", other, enabled)
	add("102", "srcds_run", root, enabled)
	check(false, false)
	path := add("103", "srcds_linux", root, disabled)
	check(false, true)
	must(os.WriteFile(path, []byte(enabled), 0600))
	check(true, true)
	must(os.WriteFile(path, []byte(enabled+"truncated"), 0600))
	check(false, false)
	add("104", "srcds_linux", root, disabled)
	check(false, true)
	must(os.WriteFile(path, []byte(enabled), 0600))
	check(false, true)
}
