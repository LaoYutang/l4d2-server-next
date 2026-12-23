package logic

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/text/encoding/simplifiedchinese"
)

func TestPluginArchiveZIPCompatibility(t *testing.T) {
	store, _ := setupPluginTestPaths(t)
	legacy, err := simplifiedchinese.GBK.NewEncoder().String("left4dead2\\cfg\\中文.cfg")
	if err != nil {
		t.Fatal(err)
	}
	data := makeStoreZip(t, legacy, "说明.MD", "LICENSE", "__MACOSX/ignored", "left4dead2/.DS_Store")
	if err := UploadPlugin(bytes.NewReader(data), int64(len(data)), "演示.rar"); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"left4dead2/cfg/中文.cfg", "说明.MD", "LICENSE"} {
		if got := string(mustReadPluginFile(t, filepath.Join(store, "演示", rel))); got != "contents" {
			t.Fatalf("%s: %s", rel, got)
		}
	}
	for _, rel := range []string{"__MACOSX", "left4dead2/.DS_Store"} {
		if _, err := os.Lstat(filepath.Join(store, "演示", rel)); !os.IsNotExist(err) {
			t.Fatalf("unexpected junk %s: %v", rel, err)
		}
	}
}

func TestPluginArchiveRejectsInvalidZIP(t *testing.T) {
	const file = "left4dead2/a"
	modify := func(edit func(local, central, end []byte)) []byte {
		data := makeStoreZip(t, file)
		edit(data, data[bytes.Index(data, []byte("PK\x01\x02")):], data[len(data)-22:])
		return data
	}
	le := binary.LittleEndian
	var linked bytes.Buffer
	w := zip.NewWriter(&linked)
	if _, err := w.CreateHeader(&zip.FileHeader{Name: file, Extra: append([]byte{0x0d, 0, 13, 0}, make([]byte, 13)...)}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"unknown":          []byte("unrecognized"),
		"absolute":         makeStoreZip(t, "/left4dead2/x"),
		"drive":            makeStoreZip(t, "left4dead2/C:/x"),
		"traversal":        makeStoreZip(t, "left4dead2\\..\\outside"),
		"ignoredTraversal": makeStoreZip(t, file, "__MACOSX/../x"),
		"duplicate":        makeStoreZip(t, file, "left4dead2\\A"),
		"fileAsDirectory":  makeStoreZip(t, file, file+"/b"),
		"parentCase":       makeStoreZip(t, file+"/b", "left4dead2/A/c"),
		"symlink":          makeStoreZip(t, file+".link"),
		"unixLink":         linked.Bytes(),
		"pipe":             modify(func(_, c, _ []byte) { le.PutUint32(c[38:], 0010644<<16) }),
		"reparsePoint":     modify(func(_, c, _ []byte) { le.PutUint32(c[38:], 0x400) }),
		"localEncrypted":   modify(func(l, _, _ []byte) { l[6] |= 1 }),
		"encrypted":        modify(func(_, c, _ []byte) { c[8] |= 1 }),
		"disk":             modify(func(_, _, e []byte) { e[4] = 1 }),
		"diskStart":        modify(func(_, c, _ []byte) { c[34] = 1 }),
		"count": modify(func(_, _, e []byte) {
			le.PutUint16(e[8:], maxPluginEntries+1)
			le.PutUint16(e[10:], maxPluginEntries+1)
		}),
		"expanded":         modify(func(_, c, _ []byte) { le.PutUint32(c[24:], maxPluginExpanded+1) }),
		"shortDeclaration": modify(func(_, c, _ []byte) { le.PutUint32(c[24:], 1) }),
		"badSecondPlugin":  makeStoreZip(t, "A/"+file, "B/LICENSE"),
		"noGameDir":        makeStoreZip(t, "LICENSE", "README.md"),
		"onlyJunk":         makeStoreZip(t, "__MACOSX/ignored", ".DS_Store"),
	} {
		t.Run(name, func(t *testing.T) {
			store, _ := setupPluginTestPaths(t)
			if err := UploadPlugin(bytes.NewReader(data), int64(len(data)), "Test.zip"); err == nil {
				t.Fatal("accepted invalid archive")
			}
			if entries, err := os.ReadDir(store); err != nil || len(entries) != 0 {
				t.Fatalf("leftover entries: %v (%v)", entries, err)
			}
		})
	}
}

func TestPluginArchiveForcedZIP64(t *testing.T) {
	store, _ := setupPluginTestPaths(t)
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	// The central extra contains a zero 64-bit header offset and a disk number.
	extra := append([]byte{1, 0, 12, 0}, make([]byte, 12)...)
	if _, err := w.CreateHeader(&zip.FileHeader{Name: "left4dead2/empty", Extra: extra}); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	h := data[bytes.Index(data, []byte("PK\x01\x02")):]
	binary.LittleEndian.PutUint32(h[42:], 0xffffffff)
	binary.LittleEndian.PutUint16(h[34:], 0xffff)
	if err := UploadPlugin(bytes.NewReader(data), int64(len(data)), "Forced.zip"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(store, "Forced/left4dead2/empty")); err != nil {
		t.Error(err)
	}
	h[46+len("left4dead2/empty")+12] = 1
	if err := UploadPlugin(bytes.NewReader(data), int64(len(data)), "Split.zip"); err == nil || !strings.Contains(err.Error(), "分卷") {
		t.Fatalf("accepted split ZIP64: %v", err)
	}
}

func TestPluginArchiveLimits(t *testing.T) {
	if err := UploadPlugin(nil, MaxPluginUploadBytes+1, "large.rar"); err == nil {
		t.Fatal("accepted oversized input")
	}
	// Set counters near the limits instead of expanding a large archive.
	a := pluginArchive{expanded: maxPluginExpanded - 3, entries: maxPluginEntries - 2}
	if err := a.add("__MACOSX/a", 0, 3, strings.NewReader("abc")); err != nil {
		t.Fatal(err)
	}
	if err := a.add("__MACOSX/b", 0, 1, nil); err == nil {
		t.Fatal("ignored junk did not count against the output budget")
	}
	if err := a.add("__MACOSX/c", 0, 0, strings.NewReader("")); err == nil {
		t.Fatal("accepted too many entries")
	}
	a = pluginArchive{}
	src := strings.NewReader("different")
	if err := a.add("__MACOSX/a", 0, 2, src); err == nil || src.Len() != len("different")-3 {
		t.Fatal("must stop after declared size + 1")
	}
}

func TestPluginArchiveRollback(t *testing.T) {
	for _, failure := range []string{"second move", "metadata write"} {
		t.Run(failure, func(t *testing.T) {
			dir, _ := setupPluginTestPaths(t)
			store, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer store.Close()
			plugins := []stagedPlugin{
				{".stage/A", PluginMetadata{Name: "A"}},
				{".stage/B", PluginMetadata{Name: "B"}},
			}
			putPlugin(t, dir, ".stage/A", map[string]string{"a": "a"})
			if failure == "metadata write" {
				putPlugin(t, dir, ".stage/B", map[string]string{"b": "b"})
			}
			writeTestFile(t, getConfigPath(), "schema_version: 2\n")
			saves := 0
			err = moveStagedPlugins(t.Context(), store, plugins, func() error {
				saves++
				for _, p := range plugins {
					if _, err := store.Stat(p.meta.Name); err != nil {
						t.Error(err)
					}
				}
				return errors.New("simulated metadata write failure")
			})
			if err == nil || (failure == "metadata write" && saves != 1) || (failure == "second move" && saves != 0) {
				t.Fatalf("move: %v, saves: %d", err, saves)
			}
			for _, p := range plugins {
				if _, err := store.Stat(p.meta.Name); !os.IsNotExist(err) {
					t.Fatalf("partially installed: %s", p.meta.Name)
				}
			}
			if _, err := store.Stat(plugins[0].src); err != nil {
				t.Fatal("first move was not rolled back", err)
			}
			if string(mustReadPluginFile(t, getConfigPath())) != "schema_version: 2\n" {
				t.Fatal("changed configuration after failure")
			}
		})
	}
}

func TestPluginArchiveConcurrentMultiUpload(t *testing.T) {
	store, _ := setupPluginTestPaths(t)
	data := makeStoreZip(t, "A/left4dead2/a", "B/left4dead2/b")
	results := make(chan error, 2)
	for range 2 {
		go func() { results <- UploadPlugin(bytes.NewReader(data), int64(len(data)), "multi.zip") }()
	}
	e1, e2 := <-results, <-results
	if (e1 == nil) == (e2 == nil) {
		t.Fatalf("expected one success, got %v and %v", e1, e2)
	}
	before := mustReadPluginFile(t, getConfigPath())
	overlap := makeStoreZip(t, "New/left4dead2/n", "B/left4dead2/replacement")
	if err := UploadPlugin(bytes.NewReader(overlap), int64(len(overlap)), "overlap.zip"); err == nil {
		t.Fatal("accepted collision with existing plugin")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := UploadPluginContext(ctx, bytes.NewReader(data), int64(len(data)), "cancelled.zip"); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled import: %v", err)
	}
	state := mustPluginState(t)
	if len(state.Metadata) != 2 || state.Sources["A"] != "upload" || state.Sources["B"] != "upload" || !bytes.Equal(before, state.raw) {
		t.Fatal("inconsistent registration")
	}
	if entries, err := os.ReadDir(store); err != nil || len(entries) != 3 {
		t.Fatalf("expected only A, B and plugins.yaml: %v, %v", entries, err)
	}
}
