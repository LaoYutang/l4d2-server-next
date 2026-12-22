package logic

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

type storeTestTransport func(*http.Request) (*http.Response, error)

func (transport storeTestTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	return transport(r)
}

func setupStoreTest(t *testing.T, handle storeTestTransport) string {
	t.Helper()
	store := t.TempDir()
	t.Setenv(PluginStorePathEnv, store)
	origTransport, origEntries, origTasks := storeTransport, storeCache.entries, storeDownloadTasks
	storeTransport = handle
	storeCache.entries = map[storeSource]*storeManifest{}
	storeDownloadTasks = map[string]*storePluginDownloadTask{}
	t.Cleanup(func() {
		storeTransport, storeCache.entries, storeDownloadTasks = origTransport, origEntries, origTasks
	})
	return store
}

func storeTestResponse(data []byte) (*http.Response, error) {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(bytes.NewReader(data))}, nil
}

func testStorePackage(repo string, data []byte) storePackage {
	return storePackage{
		Name: "带 空格(测试) 1.2",
		Size: int64(len(data)), SHA256: fmt.Sprintf("%x", sha256.Sum256(data)),
		DownloadURL: "https://github.com/" + repo + "/releases/download/old-tag/opaque.zip",
		ReadmeURL:   "https://raw.githubusercontent.com/" + repo + "/" + strings.Repeat("a", 40) + "/plugins/" + url.PathEscape("带 空格(测试) 1.2") + "/README.md",
	}
}

func testStoreCatalog(items ...storePackage) []byte {
	data, _ := json.Marshal(storeManifest{Commit: strings.Repeat("b", 40), Plugins: items})
	return data
}

func TestOfficialStoreProxy(t *testing.T) {
	const mirror = "https://gh-proxy.laoyutang.cn/"
	for _, repo := range []string{"", DefaultPluginStoreRepo, strings.ToLower(DefaultPluginStoreRepo)} {
		if _, err := newStoreSource(repo, mirror); err != nil {
			t.Fatal(err)
		}
	}
	for _, proxy := range []string{mirror, "https://GH-PROXY.laoyutang.cn", "https://gh-proxy.laoyutang.cn.:443/base/"} {
		if _, err := newStoreSource("author/custom", proxy); err == nil || !strings.Contains(err.Error(), "仅支持官方仓库") {
			t.Errorf("invalid custom repository proxy not explained: %s", proxy)
		}
	}
	for _, proxy := range []string{"", "https://hk.gh-proxy.org/", "https://gh-proxy.laoyutang.cn.example/path/"} {
		if _, err := newStoreSource("author/custom", proxy); err != nil {
			t.Fatal(err)
		}
	}
}

func TestStoreSourcesAndRedirects(t *testing.T) {
	for _, repo := range []string{"../x", "owner/..", "owner/", "owner/repo/other", "owner/x?x", "https://github.com/owner/repo", "org\\repo", "org/%2e%2e"} {
		if _, err := newStoreSource(repo, ""); err == nil {
			t.Errorf("allowed repo %q", repo)
		}
	}
	for _, proxy := range []string{"https://gh.llkk.cc/", "http://host", "https://key@host", "https://host/../", "https://host?q=k", "https://host/#private"} {
		if _, err := newStoreSource("", proxy); err == nil {
			t.Errorf("allowed proxy %q", proxy)
		}
	}
	for _, ip := range []string{"127.0.0.1", "::1", "::ffff:10.0.0.1", "169.254.169.254", "100.64.1.1", "fc00::1", "0.0.0.0", "fe80::1"} {
		if storePublicAddress(netip.MustParseAddr(ip)) {
			t.Errorf("allowed address %s", ip)
		}
	}
	s, err := newStoreSource("owner/repo", "https://proxy.example/base/")
	if err != nil {
		t.Fatal(err)
	}
	pkg := testStorePackage(s.repo, []byte("a"))
	if !s.validPackage(pkg) {
		t.Fatal("valid package rejected")
	}
	for _, bad := range []string{
		"http://github.com/owner/repo/releases/download/v1/a.zip",
		"https://github.com/owner/repository/releases/download/v1/a.zip",
		"https://github.com/owner/repo/releases/download/../a.zip",
		"https://github.com/owner/repo/releases/download/a%2fb/x.zip",
		"https://github.com/owner/repo/releases/download/v/a.zip?access_token=x",
		"https://user@github.com/owner/repo/releases/download/v/a.zip",
		"https://github.com.example.com/owner/repo/releases/download/v/a.zip",
		"https://release-assets.githubusercontent.com/github-production-release-asset/blob.zip",
	} {
		p := pkg
		p.DownloadURL = bad
		if s.validPackage(p) {
			t.Errorf("allowed asset %s", bad)
		}
	}
	for _, bad := range []string{
		strings.Replace(pkg.ReadmeURL, s.repo, "evil/repo", 1),
		strings.Replace(pkg.ReadmeURL, strings.Repeat("a", 40), "master", 1),
		strings.Replace(pkg.ReadmeURL, "/plugins/", "/elsewhere/", 1),
		strings.Replace(pkg.ReadmeURL, "README.md", "LICENSE", 1),
		"https://127.0.0.1/README.md",
	} {
		p := pkg
		p.ReadmeURL = bad
		if s.validPackage(p) {
			t.Errorf("allowed document %s", bad)
		}
	}
	for raw, want := range map[string]bool{
		"https://github.com/owner/repo/releases/download/v2/plugins.json":                            true,
		"https://proxy.example/base/https://github.com/owner/repo/releases/download/v2/plugins.json": true,
		"https://release-assets.githubusercontent.com/github-production-release-asset/blob?sig=test": true,
		"https://github.com/owner/other/releases/download/v2/plugins.json":                           false,
		"https://proxy.example/base/https://evil.example/download":                                   false,
		"https://proxy.example.evil/base/" + s.manifestURL():                                         false,
		"https://release-assets.githubusercontent.com.evil/github-production-release-asset/blob":     false,
		"https://user@release-assets.githubusercontent.com/github-production-release-asset/blob":     false,
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if s.allowRedirect(u, s.manifestURL()) != want {
			t.Errorf("unexpected redirect decision %s", raw)
		}
	}
}

func TestStoreManifestCacheReadmeAndIsolation(t *testing.T) {
	ctx := context.Background()
	proxy := "https://proxy.example/"
	a := testStorePackage(DefaultPluginStoreRepo, []byte("one"))
	b := testStorePackage("owner/custom", []byte("second"))
	b.ReadmeURL = ""
	var calls int
	store := setupStoreTest(t, func(r *http.Request) (*http.Response, error) {
		if r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("credentials sent")
		}
		switch r.URL.String() {
		case proxy + "https://github.com/" + DefaultPluginStoreRepo + "/releases/latest/download/plugins.json":
			calls++
			if calls > 1 {
				return storeTestResponse(testStoreCatalog(a, a))
			}
			return storeTestResponse(testStoreCatalog(a))
		case "https://github.com/owner/custom/releases/latest/download/plugins.json":
			return storeTestResponse(testStoreCatalog(b))
		case proxy + a.ReadmeURL:
			return storeTestResponse([]byte("remote"))
		}
		return nil, errors.New("unexpected request")
	})
	items, err := FetchStorePlugins(ctx, false, proxy, "")
	if err != nil || len(items) != 1 || items[0].Size != a.Size || items[0].Installed {
		t.Fatalf("first: %+v %v", items, err)
	}
	if err = os.Mkdir(filepath.Join(store, a.Name), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err = FetchStorePlugins(ctx, true, proxy, ""); err == nil {
		t.Fatal("accepted invalid refresh")
	}
	items, err = FetchStorePlugins(ctx, false, proxy, DefaultPluginStoreRepo)
	if err != nil || !items[0].Installed || calls != 2 {
		t.Fatalf("lost cache or stale local state: %+v %v", items, err)
	}
	if _, err = FetchStorePlugins(ctx, false, "", ""); err == nil {
		t.Fatal("proxy cache reused for direct connection")
	}
	items, err = FetchStorePlugins(ctx, false, "", "owner/custom")
	if err != nil || items[0].Size != b.Size {
		t.Fatalf("wrong repo: %+v %v", items, err)
	}
	if text, file, err := FetchStorePluginReadme(ctx, a.Name, proxy, ""); err != nil || text != "remote" || file != "README.md" {
		t.Fatalf("readme %q %q %v", text, file, err)
	}
	if text, _, err := FetchStorePluginReadme(ctx, b.Name, "", "owner/custom"); err != nil || text != "" {
		t.Fatal("missing optional README", err)
	}
	if _, err = StartStorePluginDownload(ctx, a.Name, proxy, ""); err == nil {
		t.Fatal("allowed overwrite")
	}
	if _, err = StartStorePluginDownload(ctx, "../abc", proxy, ""); err == nil {
		t.Fatal("allowed traversal")
	}
}

func makeStoreZip(t *testing.T, names ...string) []byte {
	t.Helper()
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, name := range names {
		h := &zip.FileHeader{Name: name}
		if strings.HasSuffix(name, ".link") {
			h.SetMode(os.ModeSymlink | 0777)
		}
		f, err := w.CreateHeader(h)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.Write([]byte("contents")); err != nil {
			t.Fatal(err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func TestStoreArchiveRejections(t *testing.T) {
	root, err := os.OpenRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	huge := makeStoreZip(t, "left4dead2/large")
	offset := bytes.Index(huge, []byte("PK\x01\x02"))
	binary.LittleEndian.PutUint32(huge[offset+24:], maxStoreExpanded+1)
	for _, data := range [][]byte{
		[]byte("bad zip"), huge, makeStoreZip(t, "README.md"),
		makeStoreZip(t, "left4dead2/../escape"), makeStoreZip(t, "left4dead2/..\\escape"),
		makeStoreZip(t, "/tmp/file"), makeStoreZip(t, "left4dead2/a.link"), makeStoreZip(t, "One/left4dead2/a", "Two/left4dead2/b"),
		makeStoreZip(t, "left4dead2/a", "left4dead2/A"),
	} {
		if err := extractStorePackage(context.Background(), bytes.NewReader(data), int64(len(data)), root); err == nil {
			t.Error("accepted invalid zip")
		}
	}
}

func awaitStoreTask(t *testing.T, name string) StorePluginDownloadProgress {
	t.Helper()
	until := time.Now().Add(10 * time.Second)
	for time.Now().Before(until) {
		for _, p := range ListStorePluginDownloadProgress("") {
			if p.Name == name && !activeStoreDownload(p.Status) {
				return p
			}
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("store download did not finish")
	return StorePluginDownloadProgress{}
}

func TestStorePackageInstall(t *testing.T) {
	for _, scenario := range []string{"retry", "cancel", "digest", "short", "overflow", "archive", "collision"} {
		t.Run(scenario, func(t *testing.T) {
			data := makeStoreZip(t, "LICENSE", "README.md", "left4dead2/addons/sourcemod/plugins/test.smx", "__MACOSX/ignored")
			if scenario == "archive" {
				data = makeStoreZip(t, "left4dead2/test.cfg", "other/left4dead2/a")
			}
			pkg := testStorePackage(DefaultPluginStoreRepo, data)
			switch scenario {
			case "digest":
				pkg.SHA256 = strings.Repeat("0", 64)
			case "short":
				pkg.Size++
			case "overflow":
				pkg.Size--
			}
			var attempts atomic.Int32
			started := make(chan struct{})
			resume := make(chan struct{})
			store := setupStoreTest(t, func(r *http.Request) (*http.Response, error) {
				if strings.HasSuffix(r.URL.Path, "/plugins.json") {
					return storeTestResponse(testStoreCatalog(pkg))
				}
				if r.URL.String() != pkg.DownloadURL {
					return nil, errors.New("wrong release URL")
				}
				n := attempts.Add(1)
				switch scenario {
				case "retry":
					if n == 1 {
						return storeTestResponse(data[:8])
					}
				case "cancel":
					close(started)
					<-r.Context().Done()
					return nil, r.Context().Err()
				case "collision":
					close(started)
					<-resume
				}
				return storeTestResponse(data)
			})
			initial, err := StartStorePluginDownload(context.Background(), pkg.Name, "", "")
			if err != nil || initial.Total != pkg.Size {
				t.Fatal("start", initial, err)
			}
			dest := filepath.Join(store, pkg.Name)
			if scenario == "cancel" || scenario == "collision" {
				select {
				case <-started:
				case <-time.After(5 * time.Second):
					t.Fatal("download not started")
				}
				if scenario == "cancel" {
					if _, err := CancelStorePluginDownload(pkg.Name, ""); err != nil {
						t.Fatal(err)
					}
				} else {
					if err := os.Mkdir(dest, 0755); err != nil {
						t.Fatal(err)
					}
					close(resume)
				}
			}
			progress := awaitStoreTask(t, pkg.Name)
			if files, err := os.ReadDir(filepath.Join(store, DownloadTempDir)); err != nil || len(files) != 0 {
				t.Fatalf("temporary files left: %v %v", files, err)
			}
			if scenario == "retry" {
				if progress.Status != "completed" || progress.Downloaded != int64(len(data)) || attempts.Load() != 2 {
					t.Fatal(progress)
				}
				state := mustPluginState(t)
				if state.Sources[pkg.Name] != "store" || len(state.Enabled) != 0 || state.metadata(pkg.Name).Type != "sm" {
					t.Fatal("incorrect registration")
				}
				if got := string(mustReadPluginFile(t, filepath.Join(dest, "LICENSE"))); got != "contents" {
					t.Fatalf("stored LICENSE = %q", got)
				}
				return
			}
			want := StorePluginDownloadStatusFailed
			if scenario == "cancel" {
				want = StorePluginDownloadStatusCancelled
			}
			if progress.Status != want {
				t.Fatalf("expected %s: %+v", want, progress)
			}
			if scenario == "collision" {
				if files, err := os.ReadDir(dest); err != nil || len(files) != 0 {
					t.Fatal("existing folder changed")
				}
			} else if _, err := os.Lstat(dest); !os.IsNotExist(err) {
				t.Fatal("partial install visible")
			}
			if _, err := os.Stat(getConfigPath()); !os.IsNotExist(err) {
				t.Fatal("registered invalid package")
			}
		})
	}
}
