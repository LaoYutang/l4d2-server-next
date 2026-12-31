package logic

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestUnifiedPluginConfigDiscoveryAndScope(t *testing.T) {
	store, game := setupPluginTestPaths(t)
	const name = "MIX"
	const top = "cfg/sourcemod/options.CFG"
	const preset = "cfg/sourcemod/presets/options.CFG"
	const special = "cfg/sourcemod/draw_priority_memberlist.cfg"
	const generated = "cfg/sourcemod/l4d_demo.cfg"
	const generatedEMS = "ems/self/sub/Generated.JSON"
	files := map[string]string{
		"scripts/vscripts/demo.nut": "script", SMXPluginRelDir + "/l4d2_demo.SMX": "smx",
		SMXPluginRelDir + "/sub/ignored.smx": "smx", SMXPluginRelDir + "/options.smx": "smx",
		top: "health 100", preset: "health 50", special: "draw_priority_clear\ndraw_priority_add abc\n",
		"addons/sourcemod/data/options.CFG":                   "health 77",
		"addons/sourcemod/plugins/L4D2_ZKP_SuperTanksCFG.txt": "tank",
		"data/tuning.yMl": "key: 1", "settings.yaml": "level: 3", "ems/self/template.InI": "[data]",
	}
	denied := []string{"cfg/server.cfg", "cfg/banned_ip.cfg", "cfg/autoexec.cfg", "motd.txt", "addons/maplist.txt",
		"cfg/sourcemod/SOURCEMOD.cfg", "cfg/sourcemod/sm_warmode_on.cfg", "addons/metamod/metaplugins.ini",
		"addons/sourcemod/configs/Admins_simple.ini", "addons/sourcemod/configs/databases.cfg",
		"addons/sourcemod/configs/banreasons.txt", "addons/sourcemod/configs/l4d2_hostname.txt",
		"addons/sourcemod/data/left4dhooks.l4d2.cfg", "addons/sourcemod/data/gbk_unicode_map.txt",
		"addons/sourcemod/configs/SourceScramble/patch.txt", "addons/STRIPPER/maps/test.cfg",
		"sub/TrAnSlAtIoNs/secret.txt", "sub/gamedata/private.cfg", "addons/sourcemod/LICENSE.txt",
		"addons/sourcemod/plugins/README.txt", "addons/sourcemod/scripting/l4dd/left4dhooks_changelog.txt"}
	for _, p := range denied {
		files[p] = "value 123"
	}
	putPlugin(t, store, name, files)
	if err := EnablePlugin(name); err != nil {
		t.Fatal(err)
	}
	before := mustReadPluginFile(t, getConfigPath())
	for p, v := range map[string]string{generated: "rounds 2", generatedEMS: "{}",
		top: "health 125", "cfg/sourcemod/ignored.cfg": "other 1", "cfg/sourcemod/custom.cfg": "other 2",
		"ems/neighbour/secret.txt": "other", "ems/self/translations/private.txt": "other",
		"ems/self/binary.cfg": "\x00", "ems/self/large.txt": strings.Repeat("x", MaxPluginTextConfigBytes+1)} {
		writeTestFile(t, filepath.Join(game, p), v)
	}
	// Replacing the package alone must not authorize a new live path.
	putPlugin(t, store, name, map[string]string{"cfg/sourcemod/custom.cfg": "other 2"})
	standard, err := GetPluginConfigs(name)
	if err != nil || len(standard) != 3 {
		t.Fatalf("standard=%v err=%v", standard, err)
	}
	for i, p := range []string{generated, top, preset} {
		if standard[i].Path != p || !standard[i].Executable || standard[i].Revision == "" {
			t.Fatalf("unexpected %#v", standard[i])
		}
	}
	if standard[1].Cvars[0].Value != "125" {
		t.Fatal("not reading the live value")
	}
	texts, err := ListPluginTextConfigs(name)
	if err != nil {
		t.Fatal(err)
	}
	var paths []string
	for _, f := range texts {
		paths = append(paths, f.Path)
	}
	want := []string{"addons/sourcemod/data/options.CFG", special, "data/tuning.yMl", generatedEMS, "ems/self/template.InI", "settings.yaml", "addons/sourcemod/plugins/L4D2_ZKP_SuperTanksCFG.txt"}
	if !slices.Equal(paths, want) {
		t.Fatalf("text=%q want=%q", paths, want)
	}
	for _, p := range append(denied, "cfg/sourcemod/ignored.cfg", "cfg/sourcemod/custom.cfg", "ems/neighbour/secret.txt", "ems/self/translations/private.txt",
		"../outside.cfg", "ems/self/../../cfg/server.cfg", "ems\\self\\template.InI", "ems/self/file.txt:alt", "options.CFG") {
		if _, err := ReadPluginTextConfig(name, p); !errors.Is(err, ErrPluginConfigPath) {
			t.Fatalf("read %s: %v", p, err)
		}
		if _, err := SavePluginConfig(name, p, "old", map[string]string{"value": "3"}); !errors.Is(err, ErrPluginConfigPath) {
			t.Fatalf("save %s: %v", p, err)
		}
	}
	if _, err := UpdatePluginTextConfig(name, top, "exec anything", standard[1].Revision); !errors.Is(err, ErrPluginConfigPath) {
		t.Fatal(err)
	}
	doc, err := ReadPluginTextConfig(name, special)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := SavePluginConfig(name, special, doc.Revision, map[string]string{"draw_priority_add": "other"}); !errors.Is(err, ErrPluginConfigPath) {
		t.Fatal(err)
	}
	if _, err := SavePluginConfig(name, preset, standard[2].Revision, map[string]string{"health": "42"}); err != nil {
		t.Fatal(err)
	}
	if string(mustReadPluginFile(t, filepath.Join(game, top))) != "health 125" || string(mustReadPluginFile(t, filepath.Join(game, preset))) != "health 42" {
		t.Fatal("same-name preset affected another file")
	}
	if err := os.Remove(filepath.Join(game, SMXPluginRelDir, "l4d2_demo.SMX")); err != nil {
		t.Fatal(err)
	}
	if _, err := SavePluginConfig(name, generated, standard[0].Revision, map[string]string{"rounds": "4"}); !errors.Is(err, ErrPluginConfigPath) {
		t.Fatal("orphaned generated config remained editable")
	}
	if !slices.Equal(before, mustReadPluginFile(t, getConfigPath())) {
		t.Fatal("configuration changed deployment record")
	}
	if string(mustReadPluginFile(t, filepath.Join(store, name, "left4dead2", preset))) != files[preset] {
		t.Fatal("package changed")
	}
}

func TestUnifiedPluginConfigLegacyAndSharedOwnership(t *testing.T) {
	store, game := setupPluginTestPaths(t)
	const p = "cfg/sourcemod/demo.cfg"
	const f = "ems/own/settings.ini"
	putPlugin(t, store, "Legacy", map[string]string{p: "k 1", f: "x", "scripts/vscripts/test.nut": "script"})
	writeTestFile(t, filepath.Join(game, p), "k 2")
	writeTestFile(t, filepath.Join(game, f), "x")
	writeTestFile(t, getConfigPath(), "enabled_plugins:\n - name: Legacy\n   files: [cfg/sourcemod/demo.cfg, ems/own/settings.ini, scripts/vscripts/test.nut]\n")
	if files, err := GetPluginConfigs("Legacy"); err != nil || len(files) != 0 {
		t.Fatal("legacy pure NUT exposed key/value")
	}
	doc, err := ReadPluginTextConfig("Legacy", p)
	if err != nil || doc.Content != "k 2" {
		t.Fatal("legacy NUT missing", err)
	}
	putPlugin(t, store, "Other", map[string]string{SMXPluginRelDir + "/demo.smx": "smx", "ems/own/other.ini": "other"})
	if err := EnablePlugin("Other"); err != nil {
		t.Fatal(err)
	}
	files, err := ListPluginTextConfigs("Legacy")
	if err != nil || len(files) != 2 {
		t.Fatal(err, files)
	}
	for _, entry := range files {
		if entry.Editable || !reflect.DeepEqual(entry.SharedBy, []string{"Other"}) {
			t.Fatal(entry)
		}
		shared, err := ReadPluginTextConfig("Legacy", entry.Path)
		if err != nil || shared.Editable || shared.Error != entry.Error || shared.Content != string(mustReadPluginFile(t, filepath.Join(game, entry.Path))) {
			t.Fatalf("legacy shared read: %+v, %v", shared, err)
		}
	}
	if _, err := UpdatePluginTextConfig("Legacy", p, "changed", doc.Revision); !errors.Is(err, ErrPluginConfigPath) {
		t.Fatal(err)
	}
	if _, err := SavePluginConfig("Other", p, doc.Revision, map[string]string{"k": "3"}); !errors.Is(err, ErrPluginConfigPath) {
		t.Fatal(err)
	}
	if shared, err := ReadPluginTextConfig("Other", p); err != nil || shared.Content != "k 2" || shared.Editable {
		t.Fatalf("generated shared CFG: %+v, %v", shared, err)
	}
	writeTestFile(t, filepath.Join(game, "ems/own/generated.txt"), "unclaimed")
	for _, path := range []string{f, "ems/own/generated.txt", "ems/own/../own/settings.ini"} {
		if _, _, err := ListPluginConfigFiles("Other", path); !errors.Is(err, ErrPluginConfigPath) {
			t.Fatalf("unlisted EMS path %s: %v", path, err)
		}
		if got, err := ReadPluginTextConfig("Other", path); !errors.Is(err, ErrPluginConfigPath) || got.Content != "" {
			t.Fatalf("unlisted EMS read %s: %v", path, err)
		}
	}
	if err := DisablePlugin("Other"); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadPluginTextConfig("Legacy", p); err != nil {
		t.Fatal(err)
	}
}

func TestSharedPluginConfigReadOnlyLiveContent(t *testing.T) {
	store, game := setupPluginTestPaths(t)
	const cfg = "cfg/sourcemod/shared.cfg"
	const ini = "addons/sourcemod/configs/shared.ini"
	const live = "limit 7\r\n"
	commands := mockPluginRconExecutor(t, func(string) (string, error) { return "", nil })
	// Equal INI defaults and two conflicting CFG defaults must both show
	// the current game copy, never either package's original.
	for _, name := range []string{"A", "B"} {
		value := "limit 1\n"
		if name == "B" {
			value = "limit 2\n"
		}
		putPlugin(t, store, name, map[string]string{
			SMXPluginRelDir + "/" + name + ".smx": "inert", cfg: value, ini: "[default]",
		})
		if err := EnablePlugin(name); err != nil {
			t.Fatal(err)
		}
	}
	writeTestFile(t, filepath.Join(game, cfg), "\ufeff"+live)
	writeTestFile(t, filepath.Join(game, ini), "[live]")
	for name, other := range map[string]string{"A": "B", "B": "A"} {
		standard, files, err := ListPluginConfigFiles(name, "")
		if err != nil || len(standard) != 0 || len(files) != 2 {
			t.Fatalf("shared list: %+v %+v %v", standard, files, err)
		}
		for _, file := range files {
			doc, err := ReadPluginTextConfig(name, file.Path)
			want := map[string]string{cfg: live, ini: "[live]"}[file.Path]
			if err != nil || doc.Path != file.Path || doc.Content != want || doc.Editable || doc.Revision != "" ||
				doc.Error == "" || doc.Error != file.Error || !slices.Equal(doc.SharedBy, []string{other}) {
				t.Fatalf("shared read: %+v %v", doc, err)
			}
			if doc.Path == cfg && (!doc.BOM || doc.Newline != "crlf" || doc.Encoding != "utf-8") {
				t.Fatalf("lost format: %+v", doc)
			}
			if _, err := UpdatePluginTextConfig(name, file.Path, "changed", "stale"); !errors.Is(err, ErrPluginConfigPath) {
				t.Fatalf("shared text update: %v", err)
			}
		}
		if _, err := SavePluginConfig(name, cfg, "stale", map[string]string{"limit": "8"}); !errors.Is(err, ErrPluginConfigPath) {
			t.Fatalf("shared key/value update: %v", err)
		}
		if _, err := ExecPluginConfig(name, "shared.cfg", "stale"); !errors.Is(err, ErrPluginConfigExecUnavailable) {
			t.Fatalf("shared execution: %v", err)
		}
		release, err := BeginPluginTempConfig(name, cfg, "sm_cvar limit \"8\"", "stale")
		if release != nil {
			release()
		}
		if !errors.Is(err, ErrPluginConfigExecUnavailable) {
			t.Fatalf("shared temporary setting: %v", err)
		}
		if items, err := ListPluginConfigBackupCandidates(name); err != nil || len(items) != 0 {
			t.Fatalf("shared backup candidates: %+v %v", items, err)
		}
	}
	plugins, err := captureBackupPlugins()
	if err != nil || len(plugins) != 2 {
		t.Fatal(err, plugins)
	}
	for _, plugin := range plugins {
		if len(plugin.Configs) != 0 || len(plugin.TextConfigs) != 0 {
			t.Fatal("shared content in server backup")
		}
	}
	if len(*commands) != 0 || string(mustReadPluginFile(t, filepath.Join(game, cfg))) != "\ufeff"+live ||
		string(mustReadPluginFile(t, filepath.Join(game, ini))) != "[live]" {
		t.Fatal("shared inspection changed live files or sent a command")
	}
}

func TestSharedPluginConfigReadBoundaries(t *testing.T) {
	store, game := setupPluginTestPaths(t)
	const p = "data/shared.txt"
	const protected = "addons/sourcemod/configs/databases.cfg"
	for _, name := range []string{"A", "B"} {
		putPlugin(t, store, name, map[string]string{p: "text", protected: "private"})
		if err := EnablePlugin(name); err != nil {
			t.Fatal(err)
		}
	}
	deny := func(file string, want error) {
		t.Helper()
		if got, err := ReadPluginTextConfig("A", file); !errors.Is(err, want) || got.Content != "" {
			t.Fatalf("unexpected read of %q: %+v %v", file, got, err)
		}
	}
	for _, file := range []string{protected, "shared.txt", "data/../data/shared.txt", "data\\shared.txt", "other/shared.txt"} {
		deny(file, ErrPluginConfigPath)
	}
	for _, content := range []string{"binary\x00", strings.Repeat("x", MaxPluginTextConfigBytes+1)} {
		writeTestFile(t, filepath.Join(game, p), content)
		deny(p, ErrPluginConfigNotEditable)
	}
	file := filepath.Join(game, p)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	deny(p, ErrPluginConfigPath)
	if err := os.Mkdir(file, 0755); err != nil {
		t.Fatal(err)
	}
	deny(p, ErrPluginConfigPath)
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	t.Run("symlink", func(t *testing.T) {
		if err := os.Symlink(filepath.Join(game, protected), file); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		if got, err := ReadPluginTextConfig("A", p); !errors.Is(err, ErrPluginConfigPath) || got.Content != "" {
			t.Fatalf("shared symlink read: %+v, %v", got, err)
		}
	})
}

func TestTemporaryPluginConfigLegacyCandidates(t *testing.T) {
	store, game := setupPluginTestPaths(t)
	const bundled = "cfg/sourcemod/bundled.cfg"
	const preset = "cfg/sourcemod/preset/bundled.cfg"
	const upper = "cfg/sourcemod/admin.CFG"
	const generated = "cfg/sourcemod/l4d_demo.cfg"
	const upperSMX = "cfg/sourcemod/l4d_capital.cfg"
	const upperPrefix = "cfg/sourcemod/l4d_other.cfg"
	const direct = "cfg/sourcemod/L4D2_other.cfg"
	files := map[string]string{
		bundled: "health 1", preset: "health 2", upper: "health 3",
		SMXPluginRelDir + "/l4d2_demo.smx":    "inert",
		SMXPluginRelDir + "/l4d2_capital.SMX": "inert",
		SMXPluginRelDir + "/L4D2_other.smx":   "inert",
		"scripts/vscripts/mix.nut":            "inert", "ems/demo/settings.ini": "[settings]",
	}
	putPlugin(t, store, "Mix", files)
	if err := EnablePlugin("Mix"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{generated, upperSMX, upperPrefix, direct} {
		writeTestFile(t, filepath.Join(game, p), "health 4")
	}
	admin, err := PluginConfigManage.KeyValues("Mix", "")
	if err != nil || len(admin) != 7 {
		t.Fatal(err, admin)
	}
	guest, err := PluginConfigTemporary.KeyValues("Mix", "")
	if err != nil || len(guest) != 3 {
		t.Fatal(err, guest)
	}
	for _, item := range admin {
		allowed := slices.Contains([]string{bundled, generated, direct}, item.Path)
		one, err := PluginConfigTemporary.KeyValues("Mix", item.Path)
		if allowed {
			if err != nil || len(one) != 1 || one[0].Revision != item.Revision || one[0].Executable {
				t.Fatal(item.Path, one, err)
			}
		} else if !errors.Is(err, ErrPluginConfigPath) || len(one) != 0 {
			t.Fatalf("unauthorized guest path %s: %+v, %v", item.Path, one, err)
		}
		release, err := PluginConfigTemporary.BeginTempConfig("Mix", item.Path, `sm_cvar health "7"`, item.Revision)
		if release != nil {
			release()
		}
		if allowed && (release == nil || err != nil) || !allowed && (release != nil || !errors.Is(err, ErrPluginConfigPath)) {
			t.Fatalf("guest temporary permission differs for %s: %v", item.Path, err)
		}
	}
	if err := os.Remove(filepath.Join(game, SMXPluginRelDir, "l4d2_demo.smx")); err != nil {
		t.Fatal(err)
	}
	if _, err := PluginConfigTemporary.KeyValues("Mix", generated); !errors.Is(err, ErrPluginConfigPath) {
		t.Fatalf("guest retained an orphaned generated file: %v", err)
	}
}

func TestUnifiedPluginConfigLosslessSaveAndRevision(t *testing.T) {
	store, game := setupPluginTestPaths(t)
	const p = "cfg/sourcemod/file.cfg"
	const txt = "data/settings.txt"
	const source = "// 中文说明\r\n  \"level\"   2 // level\n\nurl \"a;//b\"\r"
	gbk, err := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(source))
	if err != nil {
		t.Fatal(err)
	}
	putPlugin(t, store, "Settings", map[string]string{p: string(gbk), txt: "\xef\xbb\xbfline one\r\nline two\n"})
	if err := EnablePlugin("Settings"); err != nil {
		t.Fatal(err)
	}
	stamp := time.Unix(1580000000, 0)
	for _, file := range []string{p, txt} {
		if err := os.Chtimes(filepath.Join(game, file), stamp, stamp); err != nil {
			t.Fatal(err)
		}
	}
	cfgs, err := GetPluginConfigs("Settings")
	if err != nil || len(cfgs) != 1 {
		t.Fatal(err, cfgs)
	}
	revision := cfgs[0].Revision
	if _, err := SavePluginConfig("Settings", p, revision, map[string]string{"level": "2"}); err != nil {
		t.Fatal(err)
	}
	doc, err := ReadPluginTextConfig("Settings", txt)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := UpdatePluginTextConfig("Settings", txt, "line one\nline two\n", doc.Revision); err != nil {
		t.Fatal(err)
	}
	for _, file := range []string{p, txt} {
		info, err := os.Stat(filepath.Join(game, file))
		if err != nil || !info.ModTime().Equal(stamp) {
			t.Fatalf("no-op rewrote %s", file)
		}
	}
	for _, bad := range []map[string]string{{"level": "😀"}, {"unknown": "2"}, {"level": "2\nsay x"}, {"level": strings.Repeat("a", MaxPluginTextConfigBytes)}} {
		if _, err := SavePluginConfig("Settings", p, revision, bad); err == nil {
			t.Fatal("invalid update accepted")
		}
	}
	if !slices.Equal(gbk, mustReadPluginFile(t, filepath.Join(game, p))) {
		t.Fatal("failed save wrote data")
	}
	saved, err := SavePluginConfig("Settings", p, revision, map[string]string{"level": "8"})
	if err != nil || saved.Revision == revision {
		t.Fatal(err)
	}
	want, _ := simplifiedchinese.GBK.NewEncoder().Bytes([]byte(strings.Replace(source, "   2", "   8", 1)))
	if !slices.Equal(want, mustReadPluginFile(t, filepath.Join(game, p))) {
		t.Fatal("GBK formatting changed")
	}
	if _, err := SavePluginConfig("Settings", p, revision, map[string]string{"level": "3"}); !errors.Is(err, ErrPluginConfigConflict) {
		t.Fatal(err)
	}
}

func TestUnifiedPluginConfigRevisionBoundToDeploymentAndPath(t *testing.T) {
	store, game := setupPluginTestPaths(t)
	const top = "cfg/sourcemod/a.cfg"
	const preset = "cfg/sourcemod/p/a.cfg"
	const txt = "settings.ini"
	putPlugin(t, store, "Demo", map[string]string{top: "health 1", preset: "health 1", txt: "key=value"})
	if err := EnablePlugin("Demo"); err != nil {
		t.Fatal(err)
	}
	files, err := GetPluginConfigs("Demo")
	if err != nil || len(files) != 2 {
		t.Fatal(err, files)
	}
	old := files[0].Revision
	doc, err := ReadPluginTextConfig("Demo", txt)
	if err != nil {
		t.Fatal(err)
	}
	update := map[string]string{"health": "5"}
	if _, err := SavePluginConfig("Demo", preset, old, update); !errors.Is(err, ErrPluginConfigConflict) {
		t.Fatal("another file's revision accepted")
	}
	if err := DisablePlugin("Demo"); err != nil {
		t.Fatal(err)
	}
	if err := EnablePlugin("Demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := SavePluginConfig("Demo", top, old, update); !errors.Is(err, ErrPluginConfigConflict) {
		t.Fatal("previous installation's revision accepted")
	}
	if _, err := UpdatePluginTextConfig("Demo", txt, "edited", doc.Revision); !errors.Is(err, ErrPluginConfigConflict) {
		t.Fatal("previous text revision accepted")
	}
	if string(mustReadPluginFile(t, filepath.Join(game, top))) != "health 1" {
		t.Fatal("new deployment overwritten")
	}
}

func TestUnifiedBackupMissingPluginListPreservesDeployment(t *testing.T) {
	store, game := setupPluginTestPaths(t)
	useTemporaryBackupDataPath(t)
	putPlugin(t, store, "Demo", map[string]string{"settings.ini": "live"})
	if err := EnablePlugin("Demo"); err != nil {
		t.Fatal(err)
	}
	before := mustReadPluginFile(t, getConfigPath())
	for _, input := range []string{"name: incomplete\n", "name: incomplete\nplugins: null\n", "backups:\n- name: incomplete\n  admins: []\n"} {
		if _, err := ImportBackup([]byte(input)); err == nil {
			t.Fatal("missing plugin list imported")
		}
	}
	if !slices.Equal(before, mustReadPluginFile(t, getConfigPath())) || string(mustReadPluginFile(t, filepath.Join(game, "settings.ini"))) != "live" {
		t.Fatal("invalid import changed deployment")
	}
}

func TestPluginEditorEmptyLineBetweenMixedEndings(t *testing.T) {
	doc := PluginTextConfig{Content: "A\rB\nC", Newline: "cr"}
	if got := pluginTextWithLineEndings("A\nB\nC", doc); got != doc.Content {
		t.Fatalf("unchanged editor text rewrote the file: %q", got)
	}
	if got := pluginTextWithLineEndings("A\n\nC", doc); got != "A\r\r\nC" {
		t.Fatalf("empty line lost between CR and LF: %q", got)
	}
}

func TestUnifiedPluginConfigMixedTextAndSharedRemoval(t *testing.T) {
	store, game := setupPluginTestPaths(t)
	const cfg = "cfg/sourcemod/file.cfg"
	const settings = "ems/demo/settings.txt"
	const text = "\xef\xbb\xbffirst\r\nsecond\nthird\rlast"
	putPlugin(t, store, "Owner", map[string]string{SMXPluginRelDir + "/file.smx": "smx", "ems/demo/default.ini": "[demo]"})
	putPlugin(t, store, "Also", map[string]string{cfg: "setting 2", settings: text})
	if err := EnablePlugin("Owner"); err != nil {
		t.Fatal(err)
	}
	if err := EnablePlugin("Also"); err != nil {
		t.Fatal(err)
	}
	if err := DisablePlugin("Also"); err != nil {
		t.Fatal(err)
	}
	if got := string(mustReadPluginFile(t, filepath.Join(game, cfg))); got != "setting 2" {
		t.Fatal(got)
	}
	doc, err := ReadPluginTextConfig("Owner", settings)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := UpdatePluginTextConfig("Owner", settings, "first\nchanged\nthird\nlast", doc.Revision); err != nil {
		t.Fatal(err)
	}
	if got := string(mustReadPluginFile(t, filepath.Join(game, settings))); got != strings.Replace(text, "second", "changed", 1) {
		t.Fatalf("mixed text endings lost: %q", got)
	}
}
