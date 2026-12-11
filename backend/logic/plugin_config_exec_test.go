package logic

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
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
	output, err := ExecPluginConfig(pluginName, file)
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
		if _, err := ExecPluginConfig(tc.plugin, tc.file); !errors.Is(err, tc.want) {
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
	if _, err := ExecPluginConfig("Enabled", "owned.cfg"); !errors.Is(err, ErrPluginConfigExecUnavailable) {
		t.Fatalf("directory accepted as a config: %v", err)
	}
	if len(*commands) != 0 {
		t.Fatalf("unavailable or invalid files dispatched RCON: %q", *commands)
	}
	if _, err := ExecPluginConfig("Enabled", "l4d_demo.cfg"); err != nil {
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
			output, err := ExecPluginConfig("Enabled", "owned.cfg")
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
