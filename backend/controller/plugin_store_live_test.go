package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"l4d2-manager-next/logic"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// Opt in explicitly. Use real HTTP handlers and the normal background task,
// with an empty library and no server process or plugin activation.
func TestStoreReleaseLive(t *testing.T) {
	if os.Getenv("L4D2_STORE_LIVE_TEST") != "1" {
		t.Skip("requires public GitHub downloads")
	}
	store := t.TempDir()
	t.Setenv(logic.PluginStorePathEnv, store)
	proxy := os.Getenv("L4D2_STORE_TEST_PROXY")
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("role", "admin") })
	router.POST("/plugins/store/list", GetStorePlugins)
	router.POST("/plugins/readme", GetPluginReadme)
	router.POST("/plugins/store/download", DownloadStorePlugin)
	router.POST("/plugins/store/download/status", GetStoreDownloadStatus)
	router.POST("/plugins/store/download/cancel", CancelStoreDownload)
	router.POST("/plugins/list", GetPlugins)
	call := func(t *testing.T, route, name string, fromStore bool, result any) {
		t.Helper()
		payload, _ := json.Marshal(gin.H{"proxy_url": proxy, "name": name, "from_store": fromStore, "force_refresh": route == "store/list"})
		req := httptest.NewRequest(http.MethodPost, "/plugins/"+route, bytes.NewReader(payload))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s HTTP %d: %s", route, w.Code, w.Body.String())
		}
		if err := json.Unmarshal(w.Body.Bytes(), result); err != nil {
			t.Fatal(err)
		}
	}
	var list []logic.StorePlugin
	call(t, "store/list", "", true, &list)
	if len(list) == 0 {
		t.Fatal("empty store")
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Size < list[j].Size })
	t.Logf("catalog: %d plugins", len(list))
	small := list[0]
	var linux logic.StorePlugin
	for _, p := range list {
		if strings.Contains(strings.ToLower(p.Name), "linux") {
			linux = p
		}
	}
	if linux.Size < 60<<20 {
		t.Fatal("missing Linux package")
	}
	for _, p := range []logic.StorePlugin{small, linux} {
		t.Run(fmt.Sprintf("%d", p.Size), func(t *testing.T) {
			var doc struct {
				Content  string
				Filename string `json:"file_name"`
			}
			call(t, "readme", p.Name, true, &doc)
			t.Logf("%s README %s %d bytes", p.Name, doc.Filename, len(doc.Content))
			if p == small && doc.Content == "" {
				t.Error("missing small package README")
			}
			started := time.Now()
			var task logic.StorePluginDownloadProgress
			call(t, "store/download", p.Name, true, &task)
			last := started
			for task.Status == "pending" || task.Status == "downloading" {
				time.Sleep(500 * time.Millisecond)
				var statuses []logic.StorePluginDownloadProgress
				call(t, "store/download/status", "", true, &statuses)
				for _, status := range statuses {
					if status.Name == p.Name {
						task = status
					}
				}
				if time.Since(last) > 15*time.Second {
					t.Logf("%s %d/%d after %v", task.Message, task.Downloaded, task.Total, time.Since(started).Round(time.Second))
					last = time.Now()
				}
				if time.Since(started) > 46*time.Minute {
					t.Fatal("task timeout")
				}
			}
			if task.Status != "completed" || task.Total != p.Size || task.Downloaded != p.Size {
				t.Fatalf("unexpected completion: %+v", task)
			}
			info, err := os.Stat(filepath.Join(store, p.Name, "left4dead2"))
			if err != nil || !info.IsDir() {
				t.Fatalf("missing plugin directory: %v", err)
			}
			if p == small {
				const marker = "local copy in temporary library"
				if err := os.WriteFile(filepath.Join(store, p.Name, "README.md"), []byte(marker), 0644); err != nil {
					t.Fatal(err)
				}
				var local, remote struct{ Content string }
				call(t, "readme", p.Name, false, &local)
				call(t, "readme", p.Name, true, &remote)
				if local.Content != marker || remote.Content != doc.Content || remote.Content == local.Content {
					t.Fatal("store and library README sources mixed")
				}
				t.Log("same name: local and pinned store README verified separately")
			}
			var plugins []logic.Plugin
			call(t, "list", "", true, &plugins)
			for _, local := range plugins {
				if local.Name == p.Name && local.Status == "disabled" && local.Source == "store" && local.TypeError == "" {
					t.Logf("verified %s, %d bytes, %s, disabled, %v", local.Name, p.Size, local.Type, time.Since(started).Round(time.Millisecond))
					return
				}
			}
			t.Fatalf("plugin not registered: %+v", plugins)
		})
	}
}
