package logic

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestBackupUnifiedPluginConfigRoundTrip(t *testing.T) {
	game := setupBackupTestPaths(t)
	const plugin = "Shared names"
	const top = "cfg/sourcemod/demo.cfg"
	const preset = "cfg/sourcemod/presets/demo.cfg"
	const rules = "cfg/sourcemod/members.cfg"
	const other = "addons/sourcemod/configs/demo.cfg"
	const runtime = "ems/demo/runtime/settings.YmL"
	const private = "addons/sourcemod/configs/databases.cfg"
	files := map[string]string{
		"addons/sourcemod/plugins/demo.smx": "plugin",
		"scripts/vscripts/demo.nut":         "script",
		"ems/demo/.placeholder":             "",
		top:                                 "limit 2\nkeep 5\n",
		preset:                              "limit 42\n",
		rules:                               "draw_priority_clear\ndraw_priority_add \"old\"\n",
		other:                               "\"Rules\" { \"limit\" \"80\" }\n",
		private:                             "private-default",
	}
	putPlugin(t, getStorePath(), plugin, files)
	if err := EnablePlugin(plugin); err != nil {
		t.Fatal(err)
	}
	commands := mockPluginRconExecutor(t, func(cmd string) (string, error) { t.Fatal("unexpected command", cmd); return "", nil })
	gbk, err := simplifiedchinese.GBK.NewEncoder().String("// 说明\r\n\"Rules\" {\n \"limit\" \"99\" }\r\n")
	if err != nil {
		t.Fatal(err)
	}
	saved := map[string]string{
		preset:  "\ufeff// Preset\r\nlimit 77\n",
		other:   gbk,
		rules:   "draw_priority_clear\r\ndraw_priority_add \"blue\"\n",
		runtime: "enabled: true\n",
	}
	for p, data := range saved {
		writeTestFile(t, filepath.Join(game, p), data)
	}
	writeTestFile(t, filepath.Join(game, top), "limit 3 // changed\nkeep 5\n")
	writeTestFile(t, filepath.Join(game, private), "private-local")
	if err := CreateBackup("mixed"); err != nil {
		t.Fatal(err)
	}
	data, err := ExportBackup("mixed")
	if err != nil || bytes.Contains(data, []byte("private-local")) {
		t.Fatalf("export: %v, %s", err, data)
	}
	if n, err := ImportBackup(data); err != nil || n != 1 {
		t.Fatalf("import %d, %v", n, err)
	}
	entry, err := GetBackupDetail("mixed(1)")
	if err != nil || len(entry.Plugins) != 1 {
		t.Fatalf("snapshot: %v, %+v", err, entry)
	}
	p := entry.Plugins[0]
	if len(p.TextConfigs) != len(saved) || len(p.Configs) != 1 || p.Configs[0].Name != "demo.cfg" || len(p.Configs[0].Cvars) != 1 || p.Configs[0].Cvars["limit"].Value != "3" {
		t.Fatalf("unexpected backup: %+v", p)
	}
	for _, f := range p.TextConfigs {
		if _, ok := saved[f.Path]; !ok {
			t.Errorf("unexpected text path %q", f.Path)
		}
	}
	// Restore in place. A key absent from the difference snapshot, other files
	// and the deployment identity must be left intact.
	writeTestFile(t, filepath.Join(game, top), "// Current\r\nlimit 4 // current\nkeep 8\n")
	for p := range saved {
		content := files[p]
		if p == runtime {
			content = "enabled: false\n"
		}
		writeTestFile(t, filepath.Join(game, p), content)
	}
	before := mustReadPluginFile(t, getConfigPath())
	if _, err := RestoreBackup("mixed(1)"); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(before, mustReadPluginFile(t, getConfigPath())) {
		t.Fatal("restore replaced an existing deployment")
	}
	want := func(p, expected string) {
		t.Helper()
		if got := string(mustReadPluginFile(t, filepath.Join(game, p))); got != expected {
			t.Fatalf("%s: got %q, want %q", p, got, expected)
		}
	}
	want(top, "// Current\r\nlimit 3 // current\nkeep 8\n")
	want(private, "private-local")
	for p, data := range saved {
		want(p, data)
	}
	beforeInfo, err := os.Stat(filepath.Join(game, top))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreBackup("mixed"); err != nil {
		t.Fatal(err)
	}
	afterInfo, err := os.Stat(filepath.Join(game, top))
	if err != nil || !os.SameFile(beforeInfo, afterInfo) {
		t.Fatalf("unchanged file replaced: %v", err)
	}
	if err := DisablePlugin(plugin); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(filepath.Join(game, runtime)); err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreBackup("mixed"); err != nil {
		t.Fatal(err)
	}
	want(top, "limit 3\nkeep 5\n")
	for p, data := range saved {
		want(p, data)
	}
	if len(*commands) != 0 {
		t.Fatalf("restore ran %v", *commands)
	}
}

func TestBackupPluginRestoreRejectsInvalidBeforeChangingState(t *testing.T) {
	game := setupBackupTestPaths(t)
	const plugin = "Target"
	const file = "demo.cfg"
	const top = "cfg/sourcemod/demo.cfg"
	installConfigBackupTestPlugin(t, getStorePath(), plugin, "demo", map[string]string{file: "option 1\n", "sourcemod.cfg": "option 5\n", "special.cfg": "echo one\n"})
	installConfigBackupTestPlugin(t, getStorePath(), "Current other", "unrelated", map[string]string{"unrelated.cfg": "unrelated 7\n"})
	before := mustReadPluginFile(t, getConfigPath())
	cfg := func(file, key, value string) BackupPluginConfig {
		return BackupPluginConfig{Name: file, Cvars: map[string]BackupCvar{key: {Value: value}}}
	}
	text := func(p, content string) []PluginTextBackup {
		return []PluginTextBackup{{Path: p, Content: content, Encoding: "utf-8"}}
	}
	for name, entry := range map[string]BackupPlugin{
		"traversal":               {Configs: []BackupPluginConfig{cfg("../server.cfg", "option", "7")}},
		"protected":               {Configs: []BackupPluginConfig{cfg("sourcemod.cfg", "option", "7")}},
		"foreign":                 {Configs: []BackupPluginConfig{cfg("unrelated.cfg", "unrelated", "7")}},
		"special as standard":     {Configs: []BackupPluginConfig{cfg("special.cfg", "echo", "7")}},
		"command":                 {Configs: []BackupPluginConfig{cfg(file, "echo", "x")}},
		"value":                   {Configs: []BackupPluginConfig{cfg(file, "option", "1\"\nexec test")}},
		"text overrides standard": {TextConfigs: text(top, "echo command\n")},
		"raw standard":            {TextConfigs: text(top, "option 99\n")},
		"overlap":                 {Configs: []BackupPluginConfig{cfg(file, "option", "3")}, TextConfigs: text(top, "option 33\n")},
		"too large":               {TextConfigs: text("cfg/sourcemod/special.cfg", strings.Repeat("a", MaxPluginTextConfigBytes+1))},
		"duplicate":               {Configs: []BackupPluginConfig{cfg(file, "option", "3"), cfg(file, "option", "4")}},
	} {
		t.Run(name, func(t *testing.T) {
			entry.Name = plugin
			if _, err := restoreBackupPlugins([]BackupPlugin{entry}, ""); err == nil {
				t.Fatal("unsafe restore permitted")
			}
			if !bytes.Equal(before, mustReadPluginFile(t, getConfigPath())) || string(mustReadPluginFile(t, filepath.Join(game, top))) != "option 1\n" {
				t.Fatal("unsafe restore changed state or values")
			}
		})
	}
}

func TestBackupPluginRestoreRollsBackDeploymentFailure(t *testing.T) {
	game := setupBackupTestPaths(t)
	installConfigBackupTestPlugin(t, getStorePath(), "Current", "current", map[string]string{"current.cfg": "x 1\n"})
	const current = "cfg/sourcemod/current.cfg"
	writeTestFile(t, filepath.Join(game, current), "x 777\n")
	putPlugin(t, getStorePath(), "First", map[string]string{"addons/sourcemod/plugins/first.smx": "fixture"})
	putPlugin(t, getStorePath(), "Broken", map[string]string{"blocked/fail.smx": "fixture"})
	writeTestFile(t, filepath.Join(game, "blocked"), "existing file")
	before := mustReadPluginFile(t, getConfigPath())
	if _, err := restoreBackupPlugins([]BackupPlugin{{Name: "First"}, {Name: "Broken"}}, ""); err == nil || !strings.Contains(err.Error(), "Broken") {
		t.Fatalf("expected deployment failure, got %v", err)
	}
	if !bytes.Equal(before, mustReadPluginFile(t, getConfigPath())) || string(mustReadPluginFile(t, filepath.Join(game, current))) != "x 777\n" {
		t.Fatal("rollback lost the current plugin or changed its CFG")
	}
	if _, err := os.Stat(filepath.Join(game, "addons/sourcemod/plugins/first.smx")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("partial new deployment: %v", err)
	}
}

func TestBackupPluginRestoreDoesNotOverwriteSharedDefaults(t *testing.T) {
	game := setupBackupTestPaths(t)
	installConfigBackupTestPlugin(t, getStorePath(), "Auto", "shared", nil)
	const file = "cfg/sourcemod/shared.cfg"
	writeTestFile(t, filepath.Join(game, file), "count 99\n")
	putPlugin(t, getStorePath(), "Other", map[string]string{file: "count 1\n"})
	before := mustReadPluginFile(t, getConfigPath())
	targets := []BackupPlugin{{Name: "Auto"}, {Name: "Other"}}
	if _, err := restoreBackupPlugins(targets, ""); err == nil {
		t.Fatal("conflicting shared defaults accepted")
	}
	if !bytes.Equal(before, mustReadPluginFile(t, getConfigPath())) || string(mustReadPluginFile(t, filepath.Join(game, file))) != "count 99\n" {
		t.Fatal("generated config overwritten")
	}
	putPlugin(t, getStorePath(), "Other", map[string]string{file: "count 99\n"})
	if _, err := restoreBackupPlugins(targets, ""); err != nil {
		t.Fatal(err)
	}
	if err := CreateBackup("shared"); err != nil {
		t.Fatal(err)
	}
	entry, err := GetBackupDetail("shared")
	if err != nil || len(entry.Plugins) != 2 {
		t.Fatalf("capture: %v, %+v", err, entry)
	}
	for _, p := range entry.Plugins {
		if len(p.Configs) != 0 || len(p.TextConfigs) != 0 {
			t.Fatalf("shared file was captured: %+v", p)
		}
	}
	if _, err := restoreBackupPlugins(targets[:1], ""); err != nil {
		t.Fatal(err)
	}
	if string(mustReadPluginFile(t, filepath.Join(game, file))) != "count 99\n" {
		t.Fatal("removing another owner lost generated config")
	}
}

func TestBackupMissingGeneratedFileValidatesLegacyValues(t *testing.T) {
	game := setupBackupTestPaths(t)
	installConfigBackupTestPlugin(t, getStorePath(), "Generated", "l4d2_auto", nil)
	const file = "l4d_auto.cfg"
	apply := func(key string, value BackupCvar) error {
		_, err := restoreBackupPlugins([]BackupPlugin{{Name: "Generated", Configs: []BackupPluginConfig{{Name: file, Cvars: map[string]BackupCvar{key: value}}}}}, "")
		return err
	}
	for key, value := range map[string]BackupCvar{"exec": {Value: "bad"}, "test\nexec": {Value: "bad"}, "bad_default": {Default: "x\nexec other"}, "bad_value": {Value: "x\"\nexec other"}} {
		if err := apply(key, value); err == nil {
			t.Errorf("invalid generated CFG key/value accepted %q", key)
		}
	}
	if err := apply("limit", BackupCvar{Value: "one; two", Default: "0", Description: "line one\r\nline two"}); err != nil {
		t.Fatal(err)
	}
	if got := string(mustReadPluginFile(t, filepath.Join(game, sourceModConfigDir, file))); got != "// line one\n// line two\n// Default: \"0\"\nlimit \"one; two\"\n" {
		t.Fatalf("unexpected generated file: %q", got)
	}
	if err := os.Remove(filepath.Join(game, SMXPluginRelDir, "l4d2_auto.smx")); err != nil {
		t.Fatal(err)
	}
	if files, err := ListPluginConfigBackupCandidates("Generated"); err != nil || len(files) != 0 {
		t.Fatalf("stale generated file offered: %+v, %v", files, err)
	}
	if err := apply("limit", BackupCvar{Value: "different"}); err == nil {
		t.Fatal("missing SMX could still claim generated file")
	}
}
