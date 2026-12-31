package logic

import (
	"l4d2-manager-next/consts"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
)

func TestGetPluginsHasSMX(t *testing.T) {
	storePath, _ := setupPluginTestPaths(t)

	writeTestFile(t, filepath.Join(storePath, ConfigFileName), "enabled_plugins: []\n")
	writeTestFile(t, filepath.Join(storePath, "NoSMX", "left4dead2", "cfg", "server.cfg"), "cfg")
	writeTestFile(t, filepath.Join(storePath, "HasSMX", "left4dead2", "addons", "sourcemod", "plugins", "has.smx"), "smx")
	writeTestFile(t, filepath.Join(storePath, "OnlyDisabledSMX", "left4dead2", "addons", "sourcemod", "plugins", "disabled", "off.smx"), "smx")

	plugins, err := GetPlugins()
	if err != nil {
		t.Fatalf("GetPlugins() error = %v", err)
	}

	byName := make(map[string]Plugin)
	for _, plugin := range plugins {
		byName[plugin.Name] = plugin
	}

	if byName["NoSMX"].HasSMX {
		t.Fatalf("NoSMX HasSMX = true, want false")
	}
	if !byName["HasSMX"].HasSMX {
		t.Fatalf("HasSMX HasSMX = false, want true")
	}
	if byName["OnlyDisabledSMX"].HasSMX {
		t.Fatalf("OnlyDisabledSMX HasSMX = true, want false")
	}
}

func TestGetPluginsHasConfigUsesSameCandidatesAsPluginConfigs(t *testing.T) {
	storePath, gamePath := setupPluginTestPaths(t)

	writeTestFile(t, filepath.Join(storePath, ConfigFileName), "enabled_plugins: []\n")
	writeTestFile(t, filepath.Join(storePath, "PackageCfg", "left4dead2", "cfg", "sourcemod", "package.cfg"), "package_enabled \"1\"\n")
	writeTestFile(t, filepath.Join(gamePath, "cfg", "sourcemod", "package.cfg"), "package_enabled \"1\"\n")
	writeTestFile(t, filepath.Join(storePath, "SameNameSMX", "left4dead2", "addons", "sourcemod", "plugins", "same_name.smx"), "smx")
	writeTestFile(t, filepath.Join(gamePath, "cfg", "sourcemod", "same_name.cfg"), "same_name_enabled \"1\"\n")
	writeTestFile(t, filepath.Join(storePath, "PrefixSwapSMX", "left4dead2", "addons", "sourcemod", "plugins", "l4d2_swap.smx"), "smx")
	writeTestFile(t, filepath.Join(gamePath, "cfg", "sourcemod", "l4d_swap.cfg"), "l4d_swap_enabled \"1\"\n")
	writeTestFile(t, filepath.Join(storePath, "NoCandidate", "left4dead2", "cfg", "server.cfg"), "cfg")
	writeTestFile(t, filepath.Join(storePath, "MissingServerCfg", "left4dead2", "cfg", "sourcemod", "missing.cfg"), "missing_enabled \"1\"\n")
	writeTestFile(t, filepath.Join(storePath, "NoCvars", "left4dead2", "cfg", "sourcemod", "empty.cfg"), "empty_enabled \"1\"\n")
	for _, name := range []string{"PackageCfg", "SameNameSMX", "PrefixSwapSMX", "NoCandidate", "MissingServerCfg", "NoCvars"} {
		if err := EnablePlugin(name); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Remove(filepath.Join(gamePath, "cfg/sourcemod/missing.cfg")); err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, filepath.Join(gamePath, "cfg", "sourcemod", "empty.cfg"), "// no cvars\n")

	plugins, err := GetPlugins()
	if err != nil {
		t.Fatalf("GetPlugins() error = %v", err)
	}

	byName := make(map[string]Plugin)
	for _, plugin := range plugins {
		byName[plugin.Name] = plugin
	}

	want := map[string]bool{
		"PackageCfg":       true,
		"SameNameSMX":      true,
		"PrefixSwapSMX":    true,
		"NoCandidate":      false,
		"MissingServerCfg": false,
		"NoCvars":          true, // comment-only files use the text editor
	}
	for name, expected := range want {
		plugin, ok := byName[name]
		if !ok {
			t.Fatalf("%s plugin is missing", name)
		}
		if got := plugin.HasConfig; got != expected {
			t.Fatalf("%s HasConfig = %v, want %v", name, got, expected)
		}
	}
}

func TestListPluginSMXIDsSortedAndExcludesDisabled(t *testing.T) {
	storePath, _ := setupPluginTestPaths(t)

	base := filepath.Join(storePath, "PluginHot", "left4dead2", "addons", "sourcemod", "plugins")
	writeTestFile(t, filepath.Join(base, "zeta.smx"), "smx")
	writeTestFile(t, filepath.Join(base, "alpha.smx"), "smx")
	writeTestFile(t, filepath.Join(base, "nested", "beta.smx"), "smx")
	writeTestFile(t, filepath.Join(base, "disabled", "ignored.smx"), "smx")

	got, err := listPluginSMXIDs("PluginHot")
	if err != nil {
		t.Fatalf("listPluginSMXIDs() error = %v", err)
	}

	want := []string{"alpha.smx", "nested/beta.smx", "zeta.smx"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("listPluginSMXIDs() = %v, want %v", got, want)
	}
}

func TestLoosePluginDeploymentSkipsSources(t *testing.T) {
	const smx = "addons/sourcemod/plugins/demo.smx"
	sources := []string{"addons/sourcemod/scripting/demo.sp", "addons/sourcemod/scripting/include/demo.inc", "extra.Sp", "nested/api.INC"}
	for _, tc := range []struct {
		name, kind string
		deployed   []string
	}{
		{"SM", "sm", []string{smx, "addons/sourcemod/scripting/spcomp.exe", "cfg/sourcemod/demo.cfg"}},
		{"MIX", "mix", []string{smx, "scripts/vscripts/demo.nut"}},
		{"Other", "other", []string{"demo.sp.bak", "include.inc/readme.txt", "materials/demo.vmt"}},
		{"SourcesOnly", "other", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, game := setupPluginTestPaths(t)
			files := map[string]string{}
			for _, p := range slices.Concat(sources, tc.deployed) {
				files[p] = p
			}
			putPlugin(t, store, tc.name, files)
			if err := EnablePlugin(tc.name); err != nil {
				t.Fatal(err)
			}
			if err := InitPluginMetadata(); err != nil {
				t.Fatal(err)
			}
			state := mustPluginState(t)
			if len(state.Enabled) != 1 || state.Enabled[0].DeploymentMode != "loose" || !slices.Equal(state.Enabled[0].Files, tc.deployed) {
				t.Fatalf("unexpected deployment: %+v", state.Enabled)
			}
			meta, scanned, err := scanPlugin(tc.name)
			if err != nil || meta.Type != tc.kind || len(scanned) != len(files) {
				t.Fatalf("scan: type=%s files=%v err=%v", meta.Type, scanned, err)
			}
			for _, p := range sources {
				if _, err := os.Stat(filepath.Join(game, p)); !os.IsNotExist(err) {
					t.Errorf("source deployed: %s (stat: %v)", p, err)
				}
				if string(mustReadPluginFile(t, filepath.Join(store, tc.name, "left4dead2", p))) != files[p] {
					t.Errorf("source changed: %s", p)
				}
			}
			for _, p := range tc.deployed {
				if string(mustReadPluginFile(t, filepath.Join(game, p))) != files[p] {
					t.Errorf("deployed content changed: %s", p)
				}
			}
			if err := DisablePlugin(tc.name); err != nil {
				t.Fatal(err)
			}
			for _, p := range tc.deployed {
				if _, err := os.Stat(filepath.Join(game, p)); !os.IsNotExist(err) {
					t.Errorf("file left after disable: %s (stat: %v)", p, err)
				}
			}
		})
	}
}

func TestLoosePluginPreservesPreviouslyDeployedSources(t *testing.T) {
	store, game := setupPluginTestPaths(t)
	writeTestFile(t, getConfigPath(), "enabled_plugins:\n  - name: Legacy\n    files: [demo.sp, demo.inc]\n")
	for _, p := range []string{"demo.sp", "demo.inc"} {
		writeTestFile(t, filepath.Join(game, p), "original")
	}
	putPlugin(t, store, "New", map[string]string{"demo.sp": "new", "demo.inc": "new", "demo.smx": "smx"})
	if err := InitPluginMetadata(); err != nil {
		t.Fatal(err)
	}
	if err := EnablePlugin("New"); err != nil {
		t.Fatal(err)
	}
	if err := DisablePlugin("New"); err != nil {
		t.Fatal(err)
	}
	enabled := mustPluginState(t).Enabled
	if len(enabled) != 1 || enabled[0].Name != "Legacy" || !slices.Equal(enabled[0].Files, []string{"demo.sp", "demo.inc"}) {
		t.Fatalf("legacy deployment changed: %+v", enabled)
	}
	for _, p := range enabled[0].Files {
		if string(mustReadPluginFile(t, filepath.Join(game, p))) != "original" {
			t.Errorf("legacy file changed: %s", p)
		}
	}
}

func TestEnableAndLoadPluginRollsBackOnLoadFailure(t *testing.T) {
	storePath, gamePath := setupPluginTestPaths(t)

	writeTestFile(t, filepath.Join(storePath, ConfigFileName), "enabled_plugins: []\n")
	writeTestFile(t, filepath.Join(storePath, "PluginHot", "left4dead2", "addons", "sourcemod", "plugins", "hot.smx"), "smx")
	writeTestFile(t, filepath.Join(storePath, "PluginHot", "left4dead2", "cfg", "sourcemod", "hot.cfg"), "cfg")

	fixture := newLoadBatchFixture(t, nil)
	fixture.failLoad["hot.smx"] = true

	err := EnableAndLoadPlugin("PluginHot")
	if err == nil || !strings.Contains(err.Error(), "load smx plugin hot.smx failed") {
		t.Fatalf("EnableAndLoadPlugin() error = %v, want load failure", err)
	}

	if got, want := *fixture.commands, []string{`sm plugins info "hot.smx"`, `sm plugins load "hot.smx"`, `sm plugins info "hot.smx"`, `sm plugins info "hot.smx"`}; !reflect.DeepEqual(got, want) {
		t.Fatalf("commands = %v, want %v", got, want)
	}
	if _, err := os.Stat(filepath.Join(gamePath, "addons", "sourcemod", "plugins", "hot.smx")); !os.IsNotExist(err) {
		t.Fatalf("hot.smx still exists after rollback: %v", err)
	}

	plugins, err := GetPlugins()
	if err != nil {
		t.Fatalf("GetPlugins() error = %v", err)
	}
	for _, plugin := range plugins {
		if plugin.Name == "PluginHot" && plugin.Status != "disabled" {
			t.Fatalf("PluginHot status = %s, want disabled", plugin.Status)
		}
	}
}

func TestLoadPluginLoadsEnabledSMXWithoutChangingStatus(t *testing.T) {
	storePath, _ := setupPluginTestPaths(t)

	writeTestFile(t, filepath.Join(storePath, ConfigFileName), "enabled_plugins: []\n")
	writeTestFile(t, filepath.Join(storePath, "PluginHot", "left4dead2", "addons", "sourcemod", "plugins", "alpha.smx"), "smx")
	writeTestFile(t, filepath.Join(storePath, "PluginHot", "left4dead2", "addons", "sourcemod", "plugins", "nested", "beta.smx"), "smx")

	if err := EnablePlugin("PluginHot"); err != nil {
		t.Fatalf("EnablePlugin() error = %v", err)
	}

	fixture := newLoadBatchFixture(t, nil)

	if err := LoadPlugin("PluginHot"); err != nil {
		t.Fatalf("LoadPlugin() error = %v", err)
	}

	wantCommands := []string{
		`sm plugins info "alpha.smx"`,
		`sm plugins info "nested/beta.smx"`,
		`sm plugins load "alpha.smx"`,
		`sm plugins info "alpha.smx"`,
		`sm plugins load "nested/beta.smx"`,
		`sm plugins info "nested/beta.smx"`,
	}
	if !reflect.DeepEqual(*fixture.commands, wantCommands) {
		t.Fatalf("commands = %v, want %v", *fixture.commands, wantCommands)
	}

	plugins, err := GetPlugins()
	if err != nil {
		t.Fatalf("GetPlugins() error = %v", err)
	}
	found := false
	for _, plugin := range plugins {
		if plugin.Name == "PluginHot" {
			found = true
			if plugin.Status != "enabled" {
				t.Fatalf("PluginHot status = %s, want enabled", plugin.Status)
			}
		}
	}
	if !found {
		t.Fatal("PluginHot is missing from plugin list")
	}
}

func TestLoadPluginRejectsDisabledPlugin(t *testing.T) {
	storePath, _ := setupPluginTestPaths(t)

	writeTestFile(t, filepath.Join(storePath, ConfigFileName), "enabled_plugins: []\n")
	writeTestFile(t, filepath.Join(storePath, "PluginHot", "left4dead2", "addons", "sourcemod", "plugins", "hot.smx"), "smx")

	commands := mockPluginRconExecutor(t, func(cmd string) (string, error) {
		return "[SM] OK", nil
	})

	err := LoadPlugin("PluginHot")
	if err == nil || !strings.Contains(err.Error(), "is not enabled") {
		t.Fatalf("LoadPlugin() error = %v, want disabled plugin error", err)
	}
	if len(*commands) != 0 {
		t.Fatalf("commands = %v, want none", *commands)
	}
}

func TestReloadPluginReloadsEnabledSMXWithoutChangingStatus(t *testing.T) {
	storePath, _ := setupPluginTestPaths(t)

	writeTestFile(t, filepath.Join(storePath, ConfigFileName), "enabled_plugins: []\n")
	writeTestFile(t, filepath.Join(storePath, "PluginHot", "left4dead2", "addons", "sourcemod", "plugins", "alpha.smx"), "smx")
	writeTestFile(t, filepath.Join(storePath, "PluginHot", "left4dead2", "addons", "sourcemod", "plugins", "nested", "beta.smx"), "smx")

	if err := EnablePlugin("PluginHot"); err != nil {
		t.Fatalf("EnablePlugin() error = %v", err)
	}

	commands := mockPluginRconExecutor(t, func(cmd string) (string, error) {
		return "[SM] OK", nil
	})

	if err := ReloadPlugin("PluginHot"); err != nil {
		t.Fatalf("ReloadPlugin() error = %v", err)
	}

	wantCommands := []string{
		`sm plugins reload "alpha.smx"`,
		`sm plugins reload "nested/beta.smx"`,
	}
	if !reflect.DeepEqual(*commands, wantCommands) {
		t.Fatalf("commands = %v, want %v", *commands, wantCommands)
	}

	plugins, err := GetPlugins()
	if err != nil {
		t.Fatalf("GetPlugins() error = %v", err)
	}
	for _, plugin := range plugins {
		if plugin.Name == "PluginHot" && plugin.Status != "enabled" {
			t.Fatalf("PluginHot status = %s, want enabled", plugin.Status)
		}
	}
}

func TestReloadPluginRejectsDisabledPlugin(t *testing.T) {
	storePath, _ := setupPluginTestPaths(t)

	writeTestFile(t, filepath.Join(storePath, ConfigFileName), "enabled_plugins: []\n")
	writeTestFile(t, filepath.Join(storePath, "PluginHot", "left4dead2", "addons", "sourcemod", "plugins", "hot.smx"), "smx")

	commands := mockPluginRconExecutor(t, func(cmd string) (string, error) {
		return "[SM] OK", nil
	})

	err := ReloadPlugin("PluginHot")
	if err == nil || !strings.Contains(err.Error(), "is not enabled") {
		t.Fatalf("ReloadPlugin() error = %v, want disabled plugin error", err)
	}
	if len(*commands) != 0 {
		t.Fatalf("commands = %v, want none", *commands)
	}
}

func TestUnloadPluginUnloadsDisabledSMXWithoutChangingStatus(t *testing.T) {
	storePath, _ := setupPluginTestPaths(t)

	writeTestFile(t, filepath.Join(storePath, ConfigFileName), "enabled_plugins: []\n")
	writeTestFile(t, filepath.Join(storePath, "PluginHot", "left4dead2", "addons", "sourcemod", "plugins", "alpha.smx"), "smx")
	writeTestFile(t, filepath.Join(storePath, "PluginHot", "left4dead2", "addons", "sourcemod", "plugins", "nested", "beta.smx"), "smx")

	if err := EnablePlugin("PluginHot"); err != nil {
		t.Fatalf("EnablePlugin() error = %v", err)
	}
	if err := DisablePlugin("PluginHot"); err != nil {
		t.Fatalf("DisablePlugin() error = %v", err)
	}

	commands := mockPluginRconExecutor(t, func(cmd string) (string, error) {
		return "[SM] OK", nil
	})

	if err := UnloadPlugin("PluginHot"); err != nil {
		t.Fatalf("UnloadPlugin() error = %v", err)
	}

	wantCommands := []string{
		`sm plugins unload "nested/beta.smx"`,
		`sm plugins unload "alpha.smx"`,
	}
	if !reflect.DeepEqual(*commands, wantCommands) {
		t.Fatalf("commands = %v, want %v", *commands, wantCommands)
	}

	plugins, err := GetPlugins()
	if err != nil {
		t.Fatalf("GetPlugins() error = %v", err)
	}
	found := false
	for _, plugin := range plugins {
		if plugin.Name == "PluginHot" {
			found = true
			if plugin.Status != "disabled" {
				t.Fatalf("PluginHot status = %s, want disabled", plugin.Status)
			}
		}
	}
	if !found {
		t.Fatal("PluginHot is missing from plugin list")
	}
}

func TestUnloadPluginRejectsEnabledPlugin(t *testing.T) {
	storePath, _ := setupPluginTestPaths(t)

	writeTestFile(t, filepath.Join(storePath, ConfigFileName), "enabled_plugins: []\n")
	writeTestFile(t, filepath.Join(storePath, "PluginHot", "left4dead2", "addons", "sourcemod", "plugins", "hot.smx"), "smx")

	if err := EnablePlugin("PluginHot"); err != nil {
		t.Fatalf("EnablePlugin() error = %v", err)
	}

	commands := mockPluginRconExecutor(t, func(cmd string) (string, error) {
		return "[SM] OK", nil
	})

	err := UnloadPlugin("PluginHot")
	if err == nil || !strings.Contains(err.Error(), "is not disabled") {
		t.Fatalf("UnloadPlugin() error = %v, want enabled plugin error", err)
	}
	if len(*commands) != 0 {
		t.Fatalf("commands = %v, want none", *commands)
	}
}

func TestDisableAndUnloadPluginRollsBackOnUnloadFailure(t *testing.T) {
	storePath, gamePath := setupPluginTestPaths(t)

	writeTestFile(t, filepath.Join(storePath, ConfigFileName), "enabled_plugins: []\n")
	writeTestFile(t, filepath.Join(storePath, "PluginHot", "left4dead2", "addons", "sourcemod", "plugins", "alpha.smx"), "smx")
	writeTestFile(t, filepath.Join(storePath, "PluginHot", "left4dead2", "addons", "sourcemod", "plugins", "nested", "beta.smx"), "smx")

	if err := EnablePlugin("PluginHot"); err != nil {
		t.Fatalf("EnablePlugin() error = %v", err)
	}

	commands := mockPluginRconExecutor(t, func(cmd string) (string, error) {
		if strings.Contains(cmd, `unload "alpha.smx"`) {
			return "[SM] Failed to unload plugin", nil
		}
		return "[SM] OK", nil
	})

	err := DisableAndUnloadPlugin("PluginHot")
	if err == nil || !strings.Contains(err.Error(), "unload smx plugin alpha.smx failed") {
		t.Fatalf("DisableAndUnloadPlugin() error = %v, want unload failure", err)
	}

	wantCommands := []string{
		`sm plugins unload "nested/beta.smx"`,
		`sm plugins unload "alpha.smx"`,
		`sm plugins load "nested/beta.smx"`,
	}
	if !reflect.DeepEqual(*commands, wantCommands) {
		t.Fatalf("commands = %v, want %v", *commands, wantCommands)
	}
	if _, err := os.Stat(filepath.Join(gamePath, "addons", "sourcemod", "plugins", "alpha.smx")); err != nil {
		t.Fatalf("alpha.smx missing after rollback: %v", err)
	}
	if _, err := os.Stat(filepath.Join(gamePath, "addons", "sourcemod", "plugins", "nested", "beta.smx")); err != nil {
		t.Fatalf("nested/beta.smx missing after rollback: %v", err)
	}

	plugins, err := GetPlugins()
	if err != nil {
		t.Fatalf("GetPlugins() error = %v", err)
	}
	for _, plugin := range plugins {
		if plugin.Name == "PluginHot" && plugin.Status != "enabled" {
			t.Fatalf("PluginHot status = %s, want enabled", plugin.Status)
		}
	}
}

func setupPluginTestPaths(t *testing.T) (string, string) {
	t.Helper()

	storePath := t.TempDir()
	gamePath := t.TempDir()
	t.Setenv(PluginStorePathEnv, storePath)

	oldGamePath := consts.GamePath
	consts.GamePath = gamePath

	t.Cleanup(func() {
		consts.GamePath = oldGamePath
	})

	return storePath, gamePath
}

func mockPluginRconExecutor(t *testing.T, executor func(cmd string) (string, error)) *[]string {
	t.Helper()

	oldExecutor := executePluginRconCommand
	commands := []string{}
	executePluginRconCommand = func(cmd string) (string, error) {
		commands = append(commands, cmd)
		return executor(cmd)
	}
	t.Cleanup(func() {
		executePluginRconCommand = oldExecutor
	})

	return &commands
}
