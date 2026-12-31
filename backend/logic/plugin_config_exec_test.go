package logic

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestExecPluginConfigUsesSavedGameFile(t *testing.T) {
	store, game := setupPluginTestPaths(t)
	const pluginName, file = "Example Plugin", "mode options.cfg"
	const original = "mode_option \"1\"\n"
	const saved = "mode_option \"2\"\r\n// Keep this comment\r\n"
	putPlugin(t, store, pluginName, map[string]string{
		"addons/sourcemod/plugins/mode.smx": "smx",
		"cfg/sourcemod/" + file:             original,
	})
	if err := EnablePlugin(pluginName); err != nil {
		t.Fatal(err)
	}
	gameFile := filepath.Join(game, sourceModConfigDir, file)
	writeTestFile(t, gameFile, saved)
	storeFile := filepath.Join(store, pluginName, "left4dead2", sourceModConfigDir, file)
	checkFiles := func() {
		t.Helper()
		if got := string(mustReadPluginFile(t, gameFile)); got != saved {
			t.Fatalf("saved config changed: %q", got)
		}
		if got := string(mustReadPluginFile(t, storeFile)); got != original {
			t.Fatalf("package config changed: %q", got)
		}
	}
	commands := mockPluginRconExecutor(t, func(string) (string, error) {
		checkFiles()
		select {
		case pluginOperations <- struct{}{}:
			<-pluginOperations
		default:
			t.Error("plugin file lock was held during RCON")
		}
		if release, err := beginPluginMutation(); !errors.Is(err, ErrPluginOperationBusy) {
			if release != nil {
				release()
			}
			t.Errorf("plugin mutation not reserved during RCON: %v", err)
		}
		return "game output\n", nil
	})
	files, err := GetPluginConfigs(pluginName)
	if err != nil || len(files) != 1 || !files[0].Executable {
		t.Fatal(files, err)
	}
	output, err := ExecPluginConfig(pluginName, file, files[0].Revision)
	if err != nil || output != "game output\n" {
		t.Fatalf("output = %q, err = %v", output, err)
	}
	if want := []string{`exec "sourcemod/mode options.cfg"`}; !reflect.DeepEqual(*commands, want) {
		t.Fatalf("commands = %q, want %q", *commands, want)
	}
	checkFiles()
}

func TestExecPluginConfigRejectsUnavailableOrUnsafeFiles(t *testing.T) {
	store, game := setupPluginTestPaths(t)
	putPlugin(t, store, "Enabled", map[string]string{
		"addons/sourcemod/plugins/l4d2_demo.smx": "smx",
		"cfg/sourcemod/owned.cfg":                "owned \"1\"\n",
	})
	putPlugin(t, store, "Disabled", map[string]string{"cfg/sourcemod/foreign.cfg": "foreign \"1\"\n"})
	if err := EnablePlugin("Enabled"); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{"foreign.cfg", "l4d_demo.cfg", "later.cfg"} {
		writeTestFile(t, filepath.Join(game, sourceModConfigDir, file), "setting \"1\"\n")
	}
	writeTestFile(t, filepath.Join(store, "Enabled", "left4dead2", sourceModConfigDir, "later.cfg"), "setting \"1\"\n")
	commands := mockPluginRconExecutor(t, func(string) (string, error) { return "", nil })
	for _, tc := range []struct {
		plugin, file string
		want         error
	}{
		{"../Enabled", "owned.cfg", ErrInvalidPluginConfigExec},
		{"Enabled", "../owned.cfg", ErrInvalidPluginConfigExec},
		{"Enabled", "/sub/owned.cfg", ErrInvalidPluginConfigExec},
		{"Enabled", "sub/../owned.cfg", ErrInvalidPluginConfigExec},
		{"Enabled", "sub//owned.cfg", ErrInvalidPluginConfigExec},
		{"Enabled", "sub/./owned.cfg", ErrInvalidPluginConfigExec},
		{"Enabled", "sub;name/owned.cfg", ErrInvalidPluginConfigExec},
		{"Enabled", "sub\"name/owned.cfg", ErrInvalidPluginConfigExec},
		{"Enabled", "sub/owned.cfg", ErrPluginConfigExecUnavailable},
		{"Enabled", "cfg/sourcemod/owned.cfg", ErrPluginConfigExecUnavailable},
		{"Enabled", "sub\\owned.cfg", ErrInvalidPluginConfigExec},
		{"Enabled", "owned.txt", ErrInvalidPluginConfigExec},
		{"Enabled", "bad\"quoted.cfg", ErrInvalidPluginConfigExec},
		{"Enabled", "bad;next.cfg", ErrInvalidPluginConfigExec},
		{"Enabled", "bad\nnext.cfg", ErrInvalidPluginConfigExec},
		{"Disabled", "foreign.cfg", ErrPluginConfigExecUnavailable},
		{"Enabled", "foreign.cfg", ErrPluginConfigExecUnavailable},
		{"Enabled", "later.cfg", ErrPluginConfigExecUnavailable},
		{"Enabled", "l4d2_demo.cfg", ErrPluginConfigExecUnavailable},
	} {
		if _, err := ExecPluginConfig(tc.plugin, tc.file, "rev"); !errors.Is(err, tc.want) {
			t.Errorf("exec %q / %q = %v, want %v", tc.plugin, tc.file, err, tc.want)
		}
	}
	gameFile := filepath.Join(game, sourceModConfigDir, "owned.cfg")
	if err := os.Remove(gameFile); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(gameFile, 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := ExecPluginConfig("Enabled", "owned.cfg", "rev"); !errors.Is(err, ErrPluginConfigExecUnavailable) {
		t.Fatalf("directory accepted as a config: %v", err)
	}
	if len(*commands) != 0 {
		t.Fatalf("unavailable or invalid files dispatched RCON: %q", *commands)
	}
	files, err := GetPluginConfigs("Enabled")
	if err != nil || len(files) != 1 || !files[0].Executable {
		t.Fatal(files, err)
	}
	if _, err := ExecPluginConfig("Enabled", "l4d_demo.cfg", files[0].Revision); err != nil {
		t.Fatalf("accessible generated config rejected: %v", err)
	}
	if want := []string{`exec "sourcemod/l4d_demo.cfg"`}; !reflect.DeepEqual(*commands, want) {
		t.Fatalf("commands = %q, want %q", *commands, want)
	}
}

func TestExecPluginConfigPropagatesRCONFailures(t *testing.T) {
	store, _ := setupPluginTestPaths(t)
	putPlugin(t, store, "Enabled", map[string]string{"cfg/sourcemod/owned.cfg": "owned \"1\"\n"})
	if err := EnablePlugin("Enabled"); err != nil {
		t.Fatal(err)
	}
	files, err := GetPluginConfigs("Enabled")
	if err != nil || len(files) != 1 {
		t.Fatal(files, err)
	}
	failure := errors.New("transport closed")
	for _, tc := range []struct {
		name, output string
		transport    error
		want         error
	}{
		{"transport", "", failure, ErrPluginConfigExecRCON},
		{"missing-engine-file", "exec: couldn't exec sourcemod/owned.cfg\r\n", nil, ErrPluginConfigExecRefused},
		{"unknown-exec", "Unknown command \"exec\"\n", nil, ErrPluginConfigExecRefused},
		{"other-game-output", "Unknown command \"plugin_cvar\"\n", nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			commands := mockPluginRconExecutor(t, func(string) (string, error) { return tc.output, tc.transport })
			output, err := ExecPluginConfig("Enabled", "owned.cfg", files[0].Revision)
			if !errors.Is(err, tc.want) || tc.transport != nil && !errors.Is(err, tc.transport) {
				t.Fatalf("error = %v, want %v", err, tc.want)
			}
			if tc.want == nil && output != tc.output {
				t.Fatalf("output = %q, want %q", output, tc.output)
			}
			if len(*commands) != 1 {
				t.Fatalf("RCON called %d times", len(*commands))
			}
		})
	}
}

func TestPluginConfigCommandsRecheckDocumentAndOwnership(t *testing.T) {
	store, game := setupPluginTestPaths(t)
	const top = "cfg/sourcemod/owned.cfg"
	const preset = "cfg/sourcemod/presets/owned.cfg"
	const original = "new_cvar 1\n"
	putPlugin(t, store, "Enabled", map[string]string{
		top: original, preset: "new_cvar 3\n", "cfg/sourcemod/sourcemod.cfg": original,
		"data/owned.cfg": original, "cfg/sourcemod/other.txt": original,
	})
	if err := EnablePlugin("Enabled"); err != nil {
		t.Fatal(err)
	}
	files, err := GetPluginConfigs("Enabled")
	if err != nil || len(files) != 2 || !files[0].Executable || !files[1].Executable {
		t.Fatal(files, err)
	}
	cmds := mockPluginRconExecutor(t, func(string) (string, error) { return "", nil })
	const cmd = `sm_cvar new_cvar "draft ; // text"`
	old := files[0].Revision
	rejectTemp := func(p, command, rev string, want error) {
		t.Helper()
		release, err := BeginPluginTempConfig("Enabled", p, command, rev)
		if release != nil {
			release()
		}
		if !errors.Is(err, want) || release != nil {
			t.Fatalf("unexpected temp result for %q, %q: %v, want %v", p, command, err, want)
		}
	}
	for _, bad := range []string{`sm_cvar missing "1"`, `sm_cvar new_cvar "1";say "hi"`, `sm_cvar new_cvar 1`,
		`sm_cvar new_cvar "x\"`, "sm_cvar new_cvar \"line\nline\"", "sm_cvar new_cvar \"x\x00y\"",
		`sm_cvar protect "new_cvar"`, "sm_cvar new_cvar \"" + strings.Repeat("x", 255) + "\"",
		`exec "sourcemod/owned.cfg"`, `sm_cvar new_cvar "1" "2"`} {
		rejectTemp(top, bad, old, ErrInvalidPluginCvar)
	}
	for _, bad := range []string{"cfg/sourcemod/sourcemod.cfg", "cfg/sourcemod/../owned.cfg", "data/owned.cfg", "cfg/sourcemod/other.txt", "owned.cfg"} {
		rejectTemp(bad, cmd, old, ErrPluginConfigExecUnavailable)
	}
	if _, err := ExecPluginConfig("Enabled", files[1].FileName, old); !errors.Is(err, ErrPluginConfigConflict) {
		t.Fatal("top-level revision accepted for a preset", err)
	}
	rejectTemp(preset, cmd, old, ErrPluginConfigConflict)
	for _, tc := range files {
		release, err := BeginPluginTempConfig("Enabled", tc.Path, cmd, tc.Revision)
		if err != nil {
			t.Fatal(err)
		}
		_, saveErr := SavePluginConfig("Enabled", top, old, map[string]string{"new_cvar": "5"})
		_, execErr := ExecPluginConfig("Enabled", "owned.cfg", old)
		release()
		if !errors.Is(saveErr, ErrPluginOperationBusy) || !errors.Is(execErr, ErrPluginOperationBusy) {
			t.Fatal("overlapping operations", saveErr, execErr)
		}
	}
	target := filepath.Join(game, top)
	for _, bad := range []string{"exec server.cfg", "NEW_CVAR 3", "missing", "other 2;quit", "other 2 extra", "servercfgfile abc"} {
		writeTestFile(t, target, original+bad)
		rejectTemp(top, cmd, old, ErrPluginConfigExecUnavailable)
		if _, err := ExecPluginConfig("Enabled", "owned.cfg", old); !errors.Is(err, ErrPluginConfigExecUnavailable) {
			t.Fatal("nonstandard file accepted", err)
		}
	}
	writeTestFile(t, target, original+"// newer")
	rejectTemp(top, cmd, old, ErrPluginConfigConflict)
	if _, err := ExecPluginConfig("Enabled", "owned.cfg", old); !errors.Is(err, ErrPluginConfigConflict) {
		t.Fatal("stale file accepted", err)
	}
	writeTestFile(t, target, original)
	putPlugin(t, store, "Second", map[string]string{SMXPluginRelDir + "/owned.smx": "smx"})
	if err := EnablePlugin("Second"); err != nil {
		t.Fatal(err)
	}
	rejectTemp(top, cmd, old, ErrPluginConfigExecUnavailable)
	if _, err := ExecPluginConfig("Enabled", "owned.cfg", old); !errors.Is(err, ErrPluginConfigExecUnavailable) || len(*cmds) != 0 {
		t.Fatal(err, *cmds)
	}
}

func TestPluginConfigOnlyExecutesSelectedFile(t *testing.T) {
	store, game := setupPluginTestPaths(t)
	const top = "cfg/sourcemod/a.cfg"
	const preset = "cfg/sourcemod/presets/练习/a.cfg"
	const special = "cfg/sourcemod/presets/raw.cfg"
	putPlugin(t, store, "Mix", map[string]string{
		SMXPluginRelDir + "/a.smx": "smx", "scripts/vscripts/m.nut": "nut",
		top: "new_key 1", "cfg/sourcemod/b.cfg": "some_key 5", preset: "new_key 9", special: "k 1\nk 2",
	})
	if err := EnablePlugin("Mix"); err != nil {
		t.Fatal(err)
	}
	files, texts, err := ListPluginConfigFiles("Mix", preset)
	if err != nil || len(files) != 1 || len(texts) != 0 || files[0].Path != preset || !files[0].Executable || files[0].FileName != "presets/练习/a.cfg" {
		t.Fatal(files, texts, err)
	}
	commands := mockPluginRconExecutor(t, func(cmd string) (string, error) {
		if string(mustReadPluginFile(t, filepath.Join(game, top))) != "new_key 1" ||
			string(mustReadPluginFile(t, filepath.Join(game, preset))) != "new_key 8" {
			t.Fatal("execution before the selected save or preset replaced main value")
		}
		return "Unknown command \"new_key\"", nil
	})
	selected, err := SavePluginConfig("Mix", preset, files[0].Revision, map[string]string{"new_key": "8"})
	if err != nil || !selected.Executable {
		t.Fatal(selected, err)
	}
	if _, err := ExecPluginConfig("Mix", selected.FileName, files[0].Revision); !errors.Is(err, ErrPluginConfigConflict) {
		t.Fatal(err)
	}
	if _, err := ExecPluginConfig("Mix", "a.cfg", selected.Revision); !errors.Is(err, ErrPluginConfigConflict) {
		t.Fatal(err)
	}
	if _, err := ExecPluginConfig("Mix", "presets/raw.cfg", selected.Revision); !errors.Is(err, ErrPluginConfigExecUnavailable) {
		t.Fatal(err)
	}
	out, err := ExecPluginConfig("Mix", selected.FileName, selected.Revision)
	if err != nil || out != "Unknown command \"new_key\"" || !reflect.DeepEqual(*commands, []string{`exec "sourcemod/presets/练习/a.cfg"`}) {
		t.Fatal(out, err, *commands)
	}
	if _, err := ExecPluginConfig("Mix", selected.FileName, selected.Revision); err != nil || len(*commands) != 2 || (*commands)[0] != (*commands)[1] {
		t.Fatal("clean preset execution", err, *commands)
	}
	writeTestFile(t, filepath.Join(game, preset), "new_key 8\nexec server.cfg")
	if _, err := ExecPluginConfig("Mix", selected.FileName, selected.Revision); !errors.Is(err, ErrPluginConfigExecUnavailable) || len(*commands) != 2 {
		t.Fatal("changed to nonstandard", err, *commands)
	}
	if f, raw, err := ListPluginConfigFiles("Mix", preset); err != nil || len(f) != 0 || len(raw) != 1 || raw[0].Path != preset {
		t.Fatal(f, raw, err)
	}
	for _, bad := range []string{"cfg/sourcemod/../a.cfg", "a.cfg", "cfg/server.cfg", "ems/foreign/options.cfg"} {
		if _, _, err := ListPluginConfigFiles("Mix", bad); !errors.Is(err, ErrPluginConfigPath) {
			t.Fatal(bad, err)
		}
	}
}
