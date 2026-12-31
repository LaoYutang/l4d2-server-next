package logic

import (
	"encoding/json"
	"errors"
	"l4d2-manager-next/consts"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func setupPluginConfigBackupTestPaths(t *testing.T) (string, string) {
	t.Helper()
	useTemporaryBackupDataPath(t)
	return setupPluginTestPaths(t)
}

func installConfigBackupTestPlugin(t *testing.T, store, name, smx string, configs map[string]string) {
	t.Helper()
	root := filepath.Join(store, name, "left4dead2")
	writeTestFile(t, filepath.Join(root, SMXPluginRelDir, smx+".smx"), "test source")
	for file, contents := range configs {
		writeTestFile(t, filepath.Join(root, sourceModConfigDir, file), contents)
	}
	if err := EnablePlugin(name); err != nil {
		t.Fatal(err)
	}
}

func saveBackupTestConfig(t *testing.T, name, file string, updates map[string]string) {
	t.Helper()
	files, err := GetPluginConfigs(name)
	if err != nil {
		t.Fatal(err)
	}
	for _, cfg := range files {
		if cfg.FileName == file {
			if _, err := SavePluginConfig(name, cfg.Path, cfg.Revision, updates); err != nil {
				t.Fatal(err)
			}
			return
		}
	}
	t.Fatalf("missing standard CFG %q", file)
}

func onlyPluginConfigBackupTarget(t *testing.T, id string) PluginConfigBackupTargetRef {
	t.Helper()
	targets, err := ListPluginConfigBackupTargets(id)
	if err != nil || len(targets) != 1 {
		t.Fatalf("expected exactly one eligible target: %+v, %v", targets, err)
	}
	return targets[0]
}

func TestPluginConfigBackupSupportsMIXWithoutTouchingNUTFiles(t *testing.T) {
	store, game := setupPluginConfigBackupTestPaths(t)
	const name, cfg = "Mixed plugin", "mixed.cfg"
	const scriptPath, scriptContent = "scripts/vscripts/mixed.nut", "// Mixed script"
	const otherConfig, otherContent = "cfg/mixed.cfg", "mixed_option \"outside CVAR scope\"\n"
	files := map[string]string{
		"addons/sourcemod/plugins/mixed.smx": "SMX fixture",
		"cfg/sourcemod/" + cfg:               "mixed_option \"1\"\n",
		scriptPath:                           scriptContent,
		otherConfig:                          otherContent,
	}
	putPlugin(t, store, name, files)
	if err := EnablePlugin(name); err != nil {
		t.Fatal(err)
	}
	candidates, err := ListPluginConfigBackupCandidates(name)
	if err != nil || len(candidates) != 1 || candidates[0].FileName != cfg {
		t.Fatalf("MIX candidates: %+v, %v", candidates, err)
	}
	backup, err := CreatePluginConfigBackup(name, "", []PluginConfigBackupItemKey{{FileName: cfg, Name: "mixed_option"}})
	if err != nil {
		t.Fatal(err)
	}
	saveBackupTestConfig(t, name, cfg, map[string]string{"mixed_option": "2"})
	ref := onlyPluginConfigBackupTarget(t, backup.ID)
	preview, err := PreviewPluginConfigBackup(backup.ID, ref)
	if err != nil {
		t.Fatal(err)
	}
	if applied, err := ApplyPluginConfigBackup(backup.ID, ref, preview.PreviewToken); err != nil || applied != 1 {
		t.Fatalf("MIX apply: %d, %v", applied, err)
	}
	for _, path := range []string{scriptPath, otherConfig, "cfg/sourcemod/" + cfg} {
		if got := string(mustReadPluginFile(t, filepath.Join(game, path))); got != files[path] {
			t.Errorf("unexpected contents for %s: %q", path, got)
		}
	}
	if err := DisablePlugin(name); err != nil {
		t.Fatal(err)
	}
	if err := DeletePlugin(name); err != nil {
		t.Fatal(err)
	}
	delete(files, "addons/sourcemod/plugins/mixed.smx")
	putPlugin(t, store, name, files)
	if err := EnablePlugin(name); err != nil {
		t.Fatal(err)
	}
	if _, err := ListPluginConfigBackupCandidates(name); !errors.Is(err, ErrInvalidPluginConfigBackup) {
		t.Fatalf("pure NUT candidates: %v", err)
	}
	if targets, err := ListPluginConfigBackupTargets(backup.ID); err != nil || targets == nil || len(targets) != 0 {
		t.Fatalf("pure NUT targets: %+v, %v", targets, err)
	}
	if _, err := PreviewPluginConfigBackup(backup.ID, ref); !errors.Is(err, ErrPluginConfigBackupConflict) {
		t.Fatalf("MIX target lost after NUT replacement: %v", err)
	}
}

func TestPluginConfigBackupAppliesSelectedValuesToReplacement(t *testing.T) {
	store, game := setupPluginConfigBackupTestPaths(t)
	const name, file = "Same plugin", "source.cfg"
	const replacement = "Renamed package"
	const initial = "pace \"1\"\r\nremoved \"1\"\r\nbounded \"1\"\r\nsame \"2\"\r\nambiguous \"3\"\r\n"
	installConfigBackupTestPlugin(t, store, name, "source", map[string]string{file: initial})
	installConfigBackupTestPlugin(t, store, "Another plugin", "another", map[string]string{"another.cfg": "unrelated \"1\"\n"})
	gameConfig := filepath.Join(game, sourceModConfigDir, file)
	const saved = "// Default: \"9\"\r\npace \"5; set\"\r\nremoved 7\r\nbounded 5\r\nsame 2\r\nambiguous 3\r\n// Default: \"\"\r\nempty \"filled\"\r\nunknown \"manual\"\r\n"
	writeTestFile(t, gameConfig, saved+"sm_cvar \"query\"\r\necho \"command\"\r\n")
	if candidates, err := ListPluginConfigBackupCandidates(name); err != nil || len(candidates) != 0 {
		t.Fatalf("mixed command file must be excluded entirely: %+v, %v", candidates, err)
	}
	writeTestFile(t, gameConfig, saved)

	candidates, err := ListPluginConfigBackupCandidates(name)
	if err != nil {
		t.Fatal(err)
	}
	byName := make(map[string]PluginConfigBackupCandidate, len(candidates))
	for _, candidate := range candidates {
		byName[candidate.Name] = candidate
	}
	if pace := byName["pace"]; !pace.Changed || pace.BaselineValue == nil || *pace.BaselineValue != "1" {
		t.Fatalf("packaged baseline was not preferred: %+v", pace)
	}
	if empty := byName["empty"]; !empty.Changed || empty.BaselineValue == nil || *empty.BaselineValue != "" {
		t.Fatalf("an explicitly empty baseline was not retained: %+v", empty)
	}
	if unknown := byName["unknown"]; unknown.Name == "" || unknown.Changed || unknown.BaselineValue != nil {
		t.Fatalf("unknown baseline was not distinguished: %+v", unknown)
	}
	keys := []PluginConfigBackupItemKey{{file, "pace"}, {file, "removed"}, {file, "bounded"}, {file, "same"}, {file, "ambiguous"}}
	backup, err := CreatePluginConfigBackup(name, "  更新前  ", keys)
	if err != nil || backup.ItemCount != len(keys) || backup.Note != "更新前" {
		t.Fatalf("creating backup: %+v, %v", backup, err)
	}
	previous := onlyPluginConfigBackupTarget(t, backup.ID)
	if err := DisablePlugin(name); err != nil {
		t.Fatal(err)
	}
	if err := DeletePlugin(name); err != nil {
		t.Fatal(err)
	}
	detail, err := GetPluginConfigBackup(backup.ID)
	if err != nil || detail.Note != "更新前" || len(detail.Items) != len(keys) || detail.Items[0].Value != "5; set" {
		t.Fatalf("backup after removal: %+v, %v", detail, err)
	}
	if targets, err := ListPluginConfigBackupTargets(backup.ID); err != nil || targets == nil || len(targets) != 0 {
		t.Fatalf("targets before replacement: %+v, %v", targets, err)
	}
	const revised = "\ufeff// New settings\r\n\t\"pace\"\t\"8\" // keep\r\n// Maximum: \"4\"\n" +
		"bounded 1\r\nsame 2\r\n// Maximum: \"2\"\r\nambiguous 0\r\nnew_key 12\r\n"
	installConfigBackupTestPlugin(t, store, replacement, "source-v2", map[string]string{file: revised + "AMBIGUOUS \"1\"; unrelated 3\r\n"})
	if targets, err := ListPluginConfigBackupTargets(backup.ID); err != nil || len(targets) != 0 {
		t.Fatalf("nonstandard replacement must be excluded entirely: %+v, %v", targets, err)
	}
	writeTestFile(t, gameConfig, revised)
	ref := onlyPluginConfigBackupTarget(t, backup.ID)
	if _, err := PreviewPluginConfigBackup(backup.ID, previous); !errors.Is(err, ErrPluginConfigBackupConflict) {
		t.Fatalf("prior replacement selection returned %v", err)
	}
	preview, err := PreviewPluginConfigBackup(backup.ID, ref)
	if err != nil || preview.PluginName != name || preview.Target.PluginName != replacement {
		t.Fatalf("renamed target preview: %+v, %v", preview, err)
	}
	wantStatuses := []string{"ready", "missing", "incompatible", "same", "incompatible"}
	for i, want := range wantStatuses {
		if item := preview.Items[i]; item.Status != want {
			t.Fatalf("%s got status %s, want %s: %+v", item.Name, item.Status, want, item)
		}
	}
	if current := preview.Items[0].CurrentValue; current == nil || *current != "8" {
		t.Fatalf("unexpected current value: %v", current)
	}
	if applied, err := ApplyPluginConfigBackup(backup.ID, ref, preview.PreviewToken); err != nil || applied != 1 {
		t.Fatalf("applied %d items: %v", applied, err)
	}
	const want = "\ufeff// New settings\r\n\t\"pace\"\t\"5; set\" // keep\r\n// Maximum: \"4\"\n" +
		"bounded 1\r\nsame 2\r\n// Maximum: \"2\"\r\nambiguous 0\r\nnew_key 12\r\n"
	if got := string(mustReadPluginFile(t, gameConfig)); got != want {
		t.Fatalf("target file got %q, want %q", got, want)
	}
	if got := string(mustReadPluginFile(t, filepath.Join(game, sourceModConfigDir, "another.cfg"))); got != "unrelated \"1\"\n" {
		t.Fatalf("unrelated config changed: %q", got)
	}
	if err := DeletePluginConfigBackup(backup.ID); err != nil {
		t.Fatal(err)
	}
	if list, err := ListPluginConfigBackups(""); err != nil || list == nil || len(list) != 0 {
		t.Fatalf("backup still listed: %+v, %v", list, err)
	}
}

func TestPluginConfigBackupNeedsFreshPreviewAndRejectsSharedFiles(t *testing.T) {
	store, game := setupPluginConfigBackupTestPaths(t)
	const name, file = "Single source", "l4d_source.cfg"
	installConfigBackupTestPlugin(t, store, name, "l4d2_source", nil)
	gameConfig := filepath.Join(game, sourceModConfigDir, file)
	writeTestFile(t, gameConfig, "source_cvar \"old\"\n")
	keys := []PluginConfigBackupItemKey{{file, "source_cvar"}}
	if _, err := CreatePluginConfigBackup(name, "", []PluginConfigBackupItemKey{{"../l4d_source.cfg", "source_cvar"}}); !errors.Is(err, ErrInvalidPluginConfigBackup) {
		t.Fatalf("invalid path returned %v", err)
	}
	if _, err := CreatePluginConfigBackup(name, "", append(keys, keys...)); !errors.Is(err, ErrInvalidPluginConfigBackup) {
		t.Fatalf("duplicate keys returned %v", err)
	}
	backup, err := CreatePluginConfigBackup(name, "", keys)
	if err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(gameConfig, old, old); err != nil {
		t.Fatal(err)
	}
	if err := DisablePlugin(name); err != nil {
		t.Fatal(err)
	}
	if err := DeletePlugin(name); err != nil {
		t.Fatal(err)
	}
	installConfigBackupTestPlugin(t, store, name, "l4d2_source", nil)
	if got := string(mustReadPluginFile(t, gameConfig)); got != "source_cvar \"old\"\n" {
		t.Fatalf("expected SourceMod's generated config to survive reinstall, got %q", got)
	}
	if targets, err := ListPluginConfigBackupTargets(backup.ID); err != nil || targets == nil || len(targets) != 0 {
		t.Fatalf("stale runtime cfg should not be eligible: %+v, %v", targets, err)
	}
	if err := os.Remove(gameConfig); err != nil {
		t.Fatal(err)
	}
	if targets, err := ListPluginConfigBackupTargets(backup.ID); err != nil || targets == nil || len(targets) != 0 {
		t.Fatalf("missing runtime cfg should not be eligible: %+v, %v", targets, err)
	}
	writeTestFile(t, gameConfig, "source_cvar \"new\"\n")
	ref := onlyPluginConfigBackupTarget(t, backup.ID)
	preview, err := PreviewPluginConfigBackup(backup.ID, ref)
	if err != nil || preview.Items[0].Status != "ready" {
		t.Fatalf("generated runtime cfg: %+v, %v", preview, err)
	}
	writeTestFile(t, gameConfig, "// external edit\nsource_cvar \"new\"\n")
	if _, err := ApplyPluginConfigBackup(backup.ID, ref, preview.PreviewToken); !errors.Is(err, ErrPluginConfigBackupConflict) {
		t.Fatalf("stale preview returned %v", err)
	}
	installConfigBackupTestPlugin(t, store, "Shared", "different", map[string]string{file: "source_cvar \"shared\"\n"})
	if targets, err := ListPluginConfigBackupTargets(backup.ID); err != nil || targets == nil || len(targets) != 0 {
		t.Fatalf("shared runtime cfg should not be eligible: %+v, %v", targets, err)
	}
	preview, err = PreviewPluginConfigBackup(backup.ID, ref)
	if err != nil || preview.Items[0].Status != "incompatible" {
		t.Fatalf("shared runtime cfg: %+v, %v", preview, err)
	}
	if applied, err := ApplyPluginConfigBackup(backup.ID, ref, preview.PreviewToken); err != nil || applied != 0 {
		t.Fatalf("shared cfg applied %d items, %v", applied, err)
	}
	if got := string(mustReadPluginFile(t, gameConfig)); got != "source_cvar \"shared\"\n" {
		t.Fatalf("shared cfg changed: %q", got)
	}
}

func TestPluginConfigBackupPreservesGBKAndRejectsUnrepresentableValues(t *testing.T) {
	store, game := setupPluginConfigBackupTestPaths(t)
	const name, file = "GBK", "gbk.cfg"
	installConfigBackupTestPlugin(t, store, name, "gbk", map[string]string{file: "first \"旧值\"\nsecond \"😀\"\n"})
	backup, err := CreatePluginConfigBackup(name, "", []PluginConfigBackupItemKey{{file, "first"}, {file, "second"}})
	if err != nil {
		t.Fatal(err)
	}
	gameConfig := filepath.Join(game, sourceModConfigDir, file)
	updated, err := simplifiedchinese.GBK.NewEncoder().String("// 注释\r\nfirst 新值\r\nsecond \"默认\"\n")
	if err != nil {
		t.Fatal(err)
	}
	writeTestFile(t, gameConfig, updated)
	ref := onlyPluginConfigBackupTarget(t, backup.ID)
	preview, err := PreviewPluginConfigBackup(backup.ID, ref)
	if err != nil || preview.Items[0].Status != "ready" || preview.Items[1].Status != "incompatible" {
		t.Fatalf("GBK preview: %+v, %v", preview, err)
	}
	if applied, err := ApplyPluginConfigBackup(backup.ID, ref, preview.PreviewToken); err != nil || applied != 1 {
		t.Fatalf("applied %d items: %v", applied, err)
	}
	got, err := simplifiedchinese.GBK.NewDecoder().Bytes(mustReadPluginFile(t, gameConfig))
	if want := "// 注释\r\nfirst 旧值\r\nsecond \"默认\"\n"; err != nil || string(got) != want {
		t.Fatalf("GBK content got %q, want %q: %v", got, want, err)
	}
}

func TestPluginConfigBackupBindsPreviewToSelectedDeployment(t *testing.T) {
	store, game := setupPluginConfigBackupTestPaths(t)
	const name, file, initial = "Explicit target", "explicit.cfg", "explicit_option \"1\"\n"
	installConfigBackupTestPlugin(t, store, name, "explicit", map[string]string{file: initial})
	saveBackupTestConfig(t, name, file, map[string]string{"explicit_option": "5"})
	backup, err := CreatePluginConfigBackup(name, "", []PluginConfigBackupItemKey{{file, "explicit_option"}})
	if err != nil {
		t.Fatal(err)
	}
	saveBackupTestConfig(t, name, file, map[string]string{"explicit_option": "1"})
	oldTarget := onlyPluginConfigBackupTarget(t, backup.ID)
	first, err := PreviewPluginConfigBackup(backup.ID, oldTarget)
	if err != nil || first.Target != oldTarget || first.Items[0].Status != "ready" {
		t.Fatalf("initial target preview: %+v, %v", first, err)
	}
	if _, err := PreviewPluginConfigBackup(backup.ID, PluginConfigBackupTargetRef{PluginName: "../bad", DeploymentID: oldTarget.DeploymentID}); !errors.Is(err, ErrInvalidPluginConfigBackup) {
		t.Fatalf("invalid package path accepted: %v", err)
	}
	if _, err := ApplyPluginConfigBackup(backup.ID, PluginConfigBackupTargetRef{PluginName: name, DeploymentID: "invalid"}, first.PreviewToken); !errors.Is(err, ErrInvalidPluginConfigBackup) {
		t.Fatalf("invalid deployment ID accepted: %v", err)
	}
	if _, err := PreviewPluginConfigBackup(backup.ID, PluginConfigBackupTargetRef{PluginName: "Unavailable target", DeploymentID: oldTarget.DeploymentID}); !errors.Is(err, ErrPluginConfigBackupConflict) {
		t.Fatalf("unavailable deployment: %v", err)
	}
	if err := DisablePlugin(name); err != nil {
		t.Fatal(err)
	}
	if err := EnablePlugin(name); err != nil {
		t.Fatal(err)
	}
	newTarget := onlyPluginConfigBackupTarget(t, backup.ID)
	if newTarget == oldTarget {
		t.Fatalf("deployment ID survived disable/re-enable: %+v", newTarget)
	}
	gameConfig := filepath.Join(game, sourceModConfigDir, file)
	if got := string(mustReadPluginFile(t, gameConfig)); got != initial {
		t.Fatalf("cfg changed before apply: %q", got)
	}
	if _, err := PreviewPluginConfigBackup(backup.ID, oldTarget); !errors.Is(err, ErrPluginConfigBackupConflict) {
		t.Fatalf("stale target preview: %v", err)
	}
	for _, selected := range []PluginConfigBackupTargetRef{oldTarget, newTarget} {
		if _, err := ApplyPluginConfigBackup(backup.ID, selected, first.PreviewToken); !errors.Is(err, ErrPluginConfigBackupConflict) {
			t.Fatalf("stale preview applied to %+v: %v", selected, err)
		}
	}
	fresh, err := PreviewPluginConfigBackup(backup.ID, newTarget)
	if err != nil || fresh.PreviewToken == first.PreviewToken || fresh.Target != newTarget {
		t.Fatalf("fresh target preview: %+v, %v", fresh, err)
	}
	if applied, err := ApplyPluginConfigBackup(backup.ID, newTarget, fresh.PreviewToken); err != nil || applied != 1 {
		t.Fatalf("fresh target applied %d items: %v", applied, err)
	}
}

func TestPluginConfigBackupPreviewTokenCannotBeUsedForAnotherEligibleTarget(t *testing.T) {
	store, game := setupPluginConfigBackupTestPaths(t)
	const name, fileA, fileB = "Original", "a.cfg", "b.cfg"
	const defaultsA, defaultsB = "a_option \"1\"\n", "b_option \"1\"\n"
	installConfigBackupTestPlugin(t, store, name, "original", map[string]string{fileA: defaultsA, fileB: defaultsB})
	saveBackupTestConfig(t, name, fileA, map[string]string{"a_option": "4"})
	saveBackupTestConfig(t, name, fileB, map[string]string{"b_option": "5"})
	backup, err := CreatePluginConfigBackup(name, "", []PluginConfigBackupItemKey{{fileA, "a_option"}, {fileB, "b_option"}})
	if err != nil {
		t.Fatal(err)
	}
	if err := DisablePlugin(name); err != nil {
		t.Fatal(err)
	}
	installConfigBackupTestPlugin(t, store, "Target B", "target-b", map[string]string{fileB: defaultsB})
	installConfigBackupTestPlugin(t, store, "Target A", "target-a", map[string]string{fileA: defaultsA})
	targets, err := ListPluginConfigBackupTargets(backup.ID)
	if err != nil || len(targets) != 2 || targets[0].PluginName != "Target A" || targets[1].PluginName != "Target B" {
		t.Fatalf("eligible targets: %+v, %v", targets, err)
	}
	first, err := PreviewPluginConfigBackup(backup.ID, targets[0])
	if err != nil || first.Items[0].Status != "ready" || first.Items[1].Status != "missing" {
		t.Fatalf("first target preview: %+v, %v", first, err)
	}
	if _, err := ApplyPluginConfigBackup(backup.ID, targets[1], first.PreviewToken); !errors.Is(err, ErrPluginConfigBackupConflict) {
		t.Fatalf("first preview accepted for second target: %v", err)
	}
	second, err := PreviewPluginConfigBackup(backup.ID, targets[1])
	if err != nil || second.Items[0].Status != "missing" || second.Items[1].Status != "ready" {
		t.Fatalf("second target preview: %+v, %v", second, err)
	}
	if applied, err := ApplyPluginConfigBackup(backup.ID, targets[1], second.PreviewToken); err != nil || applied != 1 {
		t.Fatalf("second target applied %d items: %v", applied, err)
	}
	if got := string(mustReadPluginFile(t, filepath.Join(game, sourceModConfigDir, fileA))); got != defaultsA {
		t.Fatalf("unselected target changed: %q", got)
	}
	if got := string(mustReadPluginFile(t, filepath.Join(game, sourceModConfigDir, fileB))); got != "b_option \"5\"\n" {
		t.Fatalf("selected target result: %q", got)
	}
}

func TestPluginConfigBackupUsesExistingBackupAndLegacyDeployment(t *testing.T) {
	store, game := setupPluginConfigBackupTestPaths(t)
	const name, file, id = "Legacy plugin", "legacy.cfg", "ec8616ad-d1b9-4dc3-a5a0-118a25a7472c"
	const smx = "addons/sourcemod/plugins/legacy.smx"
	putPlugin(t, store, name, map[string]string{smx: "fixture", "cfg/sourcemod/" + file: "legacy_option \"1\"\n"})
	writeTestFile(t, filepath.Join(game, smx), "fixture")
	gameConfig := filepath.Join(game, sourceModConfigDir, file)
	writeTestFile(t, gameConfig, "legacy_option \"1\"\n")
	writeTestFile(t, filepath.Join(store, ConfigFileName),
		"enabled_plugins:\n  - name: Legacy plugin\n    files: ["+smx+", cfg/sourcemod/"+file+"]\n")
	legacyData := `[
		{"id":"ec8616ad-d1b9-4dc3-a5a0-118a25a7472c","plugin_name":"Legacy plugin",
		 "author":"Earlier author","version":"1.2","created_at":1,"item_count":1,
		 "items":[{"file_name":"legacy.cfg","name":"legacy_option","value":"4"}]}
	]`
	pluginStoreCopy := filepath.Join(store, pluginConfigBackupFile)
	const separateFile = "plugin library content outside the backup store"
	writeTestFile(t, pluginStoreCopy, separateFile)
	if err := MigrateWholeBackupStorage(); err != nil {
		t.Fatalf("startup must ignore the plugin store JSON: %v", err)
	}
	if backups, err := ListPluginConfigBackups(""); err != nil || len(backups) != 0 {
		t.Fatalf("plugin backups before the data file exists: %+v, %v", backups, err)
	}
	dataPath := filepath.Join(consts.ManagerDataPath, pluginConfigBackupFile)
	if _, err := os.Stat(dataPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("unexpected single-plugin migration: %v", err)
	}
	writeTestFile(t, dataPath, legacyData)

	candidates, err := ListPluginConfigBackupCandidates(name)
	if err != nil || len(candidates) != 1 {
		t.Fatalf("legacy candidates: %+v, %v", candidates, err)
	}
	ref := onlyPluginConfigBackupTarget(t, id)
	if ref.PluginName != name || !strings.HasPrefix(ref.DeploymentID, "legacy-") {
		t.Fatalf("legacy deployment has no stable ID: %+v", ref)
	}
	if err := InitPluginMetadata(); err != nil {
		t.Fatal(err)
	}
	if current := onlyPluginConfigBackupTarget(t, id); current != ref {
		t.Fatalf("metadata initialization changed the selection: %+v, was %+v", current, ref)
	}
	detail, err := GetPluginConfigBackup(id)
	if err != nil || detail.Note != "" || len(detail.Items) != 1 || detail.Items[0].Value != "4" {
		t.Fatalf("existing snapshot was changed: %+v, %v", detail, err)
	}
	public, err := json.Marshal(detail)
	if err != nil || strings.Contains(string(public), "author") || strings.Contains(string(public), "version") {
		t.Fatalf("legacy fields leaked in the response: %s, %v", public, err)
	}
	for _, invalidNote := range []string{"换行\n备注", strings.Repeat("注", 257)} {
		if _, err := CreatePluginConfigBackup(name, invalidNote, []PluginConfigBackupItemKey{{file, "legacy_option"}}); !errors.Is(err, ErrInvalidPluginConfigBackup) {
			t.Fatalf("invalid note accepted: %v", err)
		}
	}
	newBackup, err := CreatePluginConfigBackup(name, "   ", []PluginConfigBackupItemKey{{file, "legacy_option"}})
	if err != nil || newBackup.Note != "" {
		t.Fatalf("optional note: %+v, %v", newBackup, err)
	}
	assertLegacyLabels := func() {
		t.Helper()
		fileContents := string(mustReadPluginFile(t, dataPath))
		if !strings.Contains(fileContents, "\"author\": \"Earlier author\"") || !strings.Contains(fileContents, "\"version\": \"1.2\"") {
			t.Fatalf("older fields were removed from existing storage: %s", fileContents)
		}
		if got := string(mustReadPluginFile(t, pluginStoreCopy)); got != separateFile {
			t.Fatalf("plugin store file was changed: %s", got)
		}
	}
	assertLegacyLabels()
	if err := DeletePluginConfigBackup(newBackup.ID); err != nil {
		t.Fatal(err)
	}
	assertLegacyLabels()
	preview, err := PreviewPluginConfigBackup(id, ref)
	if err != nil || preview.Items[0].Status != "ready" {
		t.Fatalf("legacy deployment preview: %+v, %v", preview, err)
	}
	if applied, err := ApplyPluginConfigBackup(id, ref, preview.PreviewToken); err != nil || applied != 1 {
		t.Fatalf("legacy deployment applied %d items: %v", applied, err)
	}
}
