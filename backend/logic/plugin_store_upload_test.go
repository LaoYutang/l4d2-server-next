package logic

import (
	"bytes"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func checkStorePluginVersion(t *testing.T, name, source, version string) {
	t.Helper()
	plugins, err := GetPlugins()
	if err != nil || len(plugins) != 1 || plugins[0].Name != name || plugins[0].Source != source ||
		plugins[0].Type != "sm" || plugins[0].Status != "disabled" {
		t.Fatalf("expected one disabled %s plugin %q: %+v, %v", source, name, plugins, err)
	}
	dir := filepath.Join(getStorePath(), name)
	files, err := os.ReadDir(filepath.Join(dir, "left4dead2/addons/sourcemod/plugins"))
	if err != nil || len(files) != 1 || files[0].Name() != version+".smx" {
		t.Fatalf("expected only %s.smx, got %v, %v", version, files, err)
	}
	for _, doc := range []string{"LICENSE", "README.md"} {
		if got := string(mustReadPluginFile(t, filepath.Join(dir, doc))); got != "contents" {
			t.Fatalf("unexpected %s: %q", doc, got)
		}
	}
}

func TestStoreRefreshReinstallAndUploadExport(t *testing.T) {
	setupPluginTestPaths(t)
	resetPluginExportTasksForTest(t)
	oldZip := makeStoreZip(t, "LICENSE", "README.md", "left4dead2/addons/sourcemod/plugins/v1.smx")
	newZip := makeStoreZip(t, "LICENSE", "README.md", "left4dead2/addons/sourcemod/plugins/v2-release.smx")
	oldPkg := testStorePackage(DefaultPluginStoreRepo, oldZip)
	newPkg := testStorePackage(DefaultPluginStoreRepo, newZip)
	newPkg.DownloadURL = strings.Replace(newPkg.DownloadURL, "/old-tag/", "/new-tag/", 1)
	catalog := testStoreCatalog(oldPkg)
	setupStoreTest(t, func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case "https://github.com/" + DefaultPluginStoreRepo + "/releases/latest/download/plugins.json":
			return storeTestResponse(catalog)
		case oldPkg.DownloadURL:
			return storeTestResponse(oldZip)
		case newPkg.DownloadURL:
			return storeTestResponse(newZip)
		}
		return nil, fmt.Errorf("unexpected request: %s", r.URL)
	})
	checkListing := func(force bool, pkg storePackage, installed bool) {
		t.Helper()
		items, err := FetchStorePlugins(t.Context(), force, "", "")
		if err != nil || len(items) != 1 || items[0] != (StorePlugin{Name: pkg.Name, Size: pkg.Size, Installed: installed}) {
			t.Fatalf("unexpected catalog: %+v, %v", items, err)
		}
	}
	install := func(pkg storePackage) {
		t.Helper()
		if _, err := StartStorePluginDownload(t.Context(), pkg.Name, "", ""); err != nil {
			t.Fatal(err)
		}
		if p := awaitStoreTask(t, pkg.Name); p.Status != StorePluginDownloadStatusCompleted || p.Downloaded != pkg.Size {
			t.Fatalf("unexpected download: %+v", p)
		}
	}

	checkListing(false, oldPkg, false)
	install(oldPkg)
	checkStorePluginVersion(t, oldPkg.Name, "store", "v1")
	catalog = testStoreCatalog(newPkg)
	checkListing(false, oldPkg, true)
	checkListing(true, newPkg, true)
	// A refresh changes the release asset, but it must never replace an installed plugin.
	if _, err := StartStorePluginDownload(t.Context(), newPkg.Name, "", ""); err == nil {
		t.Fatal("store allowed overwrite")
	}
	if err := UploadPlugin(bytes.NewReader(newZip), int64(len(newZip)), newPkg.Name+".zip"); err == nil {
		t.Fatal("manual upload replaced installed store plugin")
	}
	checkStorePluginVersion(t, oldPkg.Name, "store", "v1")
	if err := DeletePlugin(oldPkg.Name); err != nil {
		t.Fatal(err)
	}
	checkListing(false, newPkg, false)
	install(newPkg)
	checkStorePluginVersion(t, newPkg.Name, "store", "v2-release")

	task, err := StartPluginExportTask()
	if err != nil {
		t.Fatal(err)
	}
	if done := waitPluginExportTask(t, task.TaskID); done.Status != PluginExportStatusCompleted {
		t.Fatal(done.Message)
	}
	zipPath, err := GetCompletedPluginExportPath(task.TaskID)
	if err != nil {
		t.Fatal(err)
	}
	data := mustReadPluginFile(t, zipPath)
	t.Setenv(PluginStorePathEnv, t.TempDir())
	if err := UploadPlugin(bytes.NewReader(data), int64(len(data)), PluginExportFileName); err != nil {
		t.Fatal(err)
	}
	checkStorePluginVersion(t, newPkg.Name, "upload", "v2-release")
	checkListing(false, newPkg, true)
}

func TestStoreDownloadDoesNotOverwriteConcurrentUpload(t *testing.T) {
	setupPluginTestPaths(t)
	remote := makeStoreZip(t, "LICENSE", "README.md", "left4dead2/addons/sourcemod/plugins/remote.smx")
	local := makeStoreZip(t, "LICENSE", "README.md", "left4dead2/addons/sourcemod/plugins/local.smx")
	pkg := testStorePackage(DefaultPluginStoreRepo, remote)
	started, resume := make(chan struct{}, 1), make(chan struct{})
	store := setupStoreTest(t, func(r *http.Request) (*http.Response, error) {
		if strings.HasSuffix(r.URL.Path, "/plugins.json") {
			return storeTestResponse(testStoreCatalog(pkg))
		}
		if r.URL.String() != pkg.DownloadURL {
			return nil, fmt.Errorf("unexpected request: %s", r.URL)
		}
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-resume:
			return storeTestResponse(remote)
		case <-time.After(15 * time.Second):
			t.Error("manual upload blocked while store download was suspended")
			return storeTestResponse(remote)
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
	})
	if _, err := StartStorePluginDownload(t.Context(), pkg.Name, "", ""); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		close(resume)
		awaitStoreTask(t, pkg.Name)
		t.Fatal("store download did not start")
	}
	err := UploadPlugin(bytes.NewReader(local), int64(len(local)), pkg.Name+".ZIP")
	close(resume)
	p := awaitStoreTask(t, pkg.Name)
	if err != nil || p.Status != StorePluginDownloadStatusFailed || !strings.Contains(p.Message, "已存在") {
		t.Fatalf("upload error: %v, download: %+v", err, p)
	}
	checkStorePluginVersion(t, pkg.Name, "upload", "local")
	if files, err := os.ReadDir(filepath.Join(store, DownloadTempDir)); err != nil || len(files) != 0 {
		t.Fatalf("download staging not cleaned: %v, %v", files, err)
	}
}
