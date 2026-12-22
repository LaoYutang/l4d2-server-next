package logic

import (
	"archive/zip"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestPluginLicenseRejectsInvalidEntries(t *testing.T) {
	for _, tc := range []struct {
		name string
		mode os.FileMode
	}{
		{"LICENSE.txt", 0}, {"license", 0}, {"NOTICE", 0}, {"docs/LICENSE", 0},
		{"../LICENSE", 0}, {"/LICENSE", 0}, {"left4dead2/../LICENSE", 0},
		{"LICENSE/", os.ModeDir}, {"LICENSE", os.ModeDir},
		{"LICENSE", os.ModeSymlink}, {"LICENSE", os.ModeNamedPipe},
	} {
		t.Run(tc.name+"-"+tc.mode.String(), func(t *testing.T) {
			var buf bytes.Buffer
			w := zip.NewWriter(&buf)
			h := &zip.FileHeader{Name: tc.name}
			h.SetMode(tc.mode | 0644)
			if _, err := w.CreateHeader(h); err != nil {
				t.Fatal(err)
			}
			if _, err := w.Create("left4dead2/test.smx"); err != nil {
				t.Fatal(err)
			}
			if err := w.Close(); err != nil {
				t.Fatal(err)
			}
			checkRejectedPluginZip(t, buf.Bytes())
		})
	}
	checkRejectedPluginZip(t, makeStoreZip(t, "LICENSE"))
	checkRejectedPluginZip(t, makeStoreZip(t, "LICENSE", "LICENSE", "left4dead2/test.smx"))
	checkRejectedPluginZip(t, makeStoreZip(t, "LICENSE", "license", "left4dead2/test.smx"))
	checkRejectedPluginZip(t, makeStoreZip(t, "A/left4dead2/a.smx", "B/LICENSE", "B/LICENSE", "B/left4dead2/b.smx"))
	checkRejectedPluginZip(t, makeStoreZip(t, "A/docs/LICENSE", "A/left4dead2/a.smx"))
}

func checkRejectedPluginZip(t *testing.T, data []byte) {
	t.Helper()
	store, _ := setupPluginTestPaths(t)
	dest, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer dest.Close()
	if err := extractStorePackage(context.Background(), bytes.NewReader(data), int64(len(data)), dest); err == nil {
		t.Error("store accepted invalid ZIP")
	}
	if err := UploadPlugin(bytes.NewReader(data), int64(len(data)), "Demo.zip"); err == nil {
		t.Error("upload accepted invalid ZIP")
	}
	if files, err := os.ReadDir(store); err != nil || len(files) != 0 {
		t.Fatalf("unexpected plugin library contents: %v, %v", files, err)
	}
}

func TestPluginLicenseUploadAndDeployment(t *testing.T) {
	store, game := setupPluginTestPaths(t)
	const smx = "addons/sourcemod/plugins/demo.smx"
	const nested = "addons/sourcemod/configs/demo/LICENSE"
	data := makeStoreZip(t, "LICENSE", "left4dead2/"+smx, "left4dead2/"+nested)
	if err := UploadPlugin(bytes.NewReader(data), int64(len(data)), "Demo.zip"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := GetPluginReadme("Demo"); err == nil {
		t.Fatal("LICENSE was treated as a README")
	}
	if err := EnablePlugin("Demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(game, "LICENSE")); !os.IsNotExist(err) {
		t.Fatalf("unexpected game root LICENSE: %v", err)
	}
	for _, path := range []string{smx, nested} {
		if got := string(mustReadPluginFile(t, filepath.Join(game, path))); got != "contents" {
			t.Fatalf("deployed %s = %q", path, got)
		}
	}
	if err := DisablePlugin("Demo"); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{smx, nested} {
		if _, err := os.Stat(filepath.Join(game, path)); !os.IsNotExist(err) {
			t.Fatalf("%s after disable: %v", path, err)
		}
	}
	if got := string(mustReadPluginFile(t, filepath.Join(store, "Demo", "LICENSE"))); got != "contents" {
		t.Fatalf("stored LICENSE = %q", got)
	}
}

func TestPluginLicenseExportAndReimport(t *testing.T) {
	store, _ := setupPluginTestPaths(t)
	resetPluginExportTasksForTest(t)
	files := map[string]string{
		"A/LICENSE":   "first license\r\n",
		"A/README.md": "说明",
		"A/left4dead2/addons/sourcemod/plugins/a.smx": "smx",
		"B/LICENSE":              "second license\n",
		"B/left4dead2/cfg/b.cfg": "cfg",
	}
	for path, content := range files {
		writeTestFile(t, filepath.Join(store, path), content)
	}
	task, err := StartPluginExportTask()
	if err != nil {
		t.Fatal(err)
	}
	if done := waitPluginExportTask(t, task.TaskID); done.Status != PluginExportStatusCompleted {
		t.Fatalf("export failed: %s", done.Message)
	}
	zipPath, err := GetCompletedPluginExportPath(task.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	data := mustReadPluginFile(t, zipPath)
	restored := t.TempDir()
	t.Setenv(PluginStorePathEnv, restored)
	if err := UploadPlugin(bytes.NewReader(data), int64(len(data)), PluginExportFileName); err != nil {
		t.Fatal(err)
	}
	for path, want := range files {
		if got := string(mustReadPluginFile(t, filepath.Join(restored, path))); got != want {
			t.Fatalf("restored %s = %q, want %q", path, got, want)
		}
	}
	if content, name, err := GetPluginReadme("A"); err != nil || name != "README.md" || content != "说明" {
		t.Fatalf("README = %q, %q, %v", name, content, err)
	}
}

func TestPluginLicenseNUTReinstallPreservesConfig(t *testing.T) {
	store, game := setupPluginTestPaths(t)
	putPlugin(t, store, "Demo", map[string]string{"scripts/vscripts/demo.nut": "old", "cfg/demo.cfg": "default"})
	license := filepath.Join(store, "Demo", "LICENSE")
	writeTestFile(t, license, "old license")
	if err := EnablePlugin("Demo"); err != nil {
		t.Fatal(err)
	}
	cfg := filepath.Join(game, "cfg/demo.cfg")
	writeTestFile(t, cfg, "edited")
	if err := DisablePlugin("Demo"); err != nil {
		t.Fatal(err)
	}
	data := makeStoreZip(t, "LICENSE", "left4dead2/scripts/vscripts/demo.nut", "left4dead2/cfg/demo.cfg")
	upload := func() error { return UploadPlugin(bytes.NewReader(data), int64(len(data)), "Demo.zip") }
	if err := upload(); err == nil {
		t.Fatal("accepted a duplicate plugin")
	}
	if got := string(mustReadPluginFile(t, license)); got != "old license" {
		t.Fatalf("duplicate upload replaced LICENSE: %q", got)
	}
	if err := DeletePlugin("Demo"); err != nil {
		t.Fatal(err)
	}
	if err := upload(); err != nil {
		t.Fatal(err)
	}
	if err := EnablePlugin("Demo"); err != nil {
		t.Fatal(err)
	}
	if got := string(mustReadPluginFile(t, license)); got != "contents" {
		t.Fatalf("replacement LICENSE = %q", got)
	}
	if got := string(mustReadPluginFile(t, cfg)); got != "edited" {
		t.Fatalf("reinstall changed NUT config: %q", got)
	}
}
