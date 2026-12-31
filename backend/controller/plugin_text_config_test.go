package controller

import (
	"bytes"
	"encoding/json"
	"l4d2-manager-next/consts"
	"l4d2-manager-next/logic"
	"l4d2-manager-next/middlewares"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestPluginTextConfigAuthorizationAndRevision(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store, game := t.TempDir(), t.TempDir()
	t.Setenv(logic.PluginStorePathEnv, store)
	oldGame := consts.GamePath
	consts.GamePath = game
	t.Cleanup(func() { consts.GamePath = oldGame })
	for p, content := range map[string]string{"scripts/vscripts/p.nut": "nut", "cfg/p.cfg": "value=1\n"} {
		file := filepath.Join(store, "P/left4dead2", p)
		if err := os.MkdirAll(filepath.Dir(file), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := logic.EnablePlugin("P"); err != nil {
		t.Fatal(err)
	}
	call := func(role, endpoint string, body any) *httptest.ResponseRecorder {
		t.Helper()
		r := gin.New()
		r.Use(func(c *gin.Context) { c.Set("role", role) })
		r.POST("/list", ListPluginTextConfigs)
		r.POST("/read", ReadPluginTextConfig)
		r.POST("/update", UpdatePluginTextConfig)
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, endpoint, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}
	for _, endpoint := range []string{"/list", "/read", "/update"} {
		if w := call("guest", endpoint, map[string]any{"name": "P", "path": "cfg/p.cfg"}); w.Code != http.StatusForbidden {
			t.Fatalf("guest %s: %d", endpoint, w.Code)
		}
	}
	w := call("admin", "/read", map[string]any{"name": "P", "path": "cfg/p.cfg"})
	if w.Code != http.StatusOK {
		t.Fatal(w.Body.String())
	}
	var cfg logic.PluginTextConfig
	if err := json.Unmarshal(w.Body.Bytes(), &cfg); err != nil {
		t.Fatal(err)
	}
	request := map[string]any{"name": "P", "path": cfg.Path, "content": "", "expected_revision": cfg.Revision}
	if w := call("admin", "/update", request); w.Code != http.StatusOK {
		t.Fatalf("clearing config failed: %s", w.Body.String())
	}
	if w := call("admin", "/update", request); w.Code != http.StatusConflict {
		t.Fatalf("stale update=%d %s", w.Code, w.Body.String())
	}
	if w := call("admin", "/read", map[string]any{"name": "P", "path": "cfg/server.cfg"}); w.Code != http.StatusForbidden {
		t.Fatalf("unowned read=%d", w.Code)
	}
	if w := call("admin", "/read", map[string]any{"name": "P", "path": "../secret.cfg"}); w.Code != http.StatusForbidden {
		t.Fatalf("traversal read=%d", w.Code)
	}
	if err := logic.DisablePlugin("P"); err != nil {
		t.Fatal(err)
	}
	if w := call("admin", "/list", map[string]any{"name": "P"}); w.Code != http.StatusBadRequest {
		t.Fatalf("disabled configs=%d", w.Code)
	}
}

func TestPluginBackupTextOnlyVisibleToAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	dataPath := setupControllerBackupStorage(t)
	data := "backups:\n  - name: backup\n    plugins:\n      - name: P\n        configs: [{name: demo.cfg, cvars: {value: {value: private-cvar}}}]\n        text_configs:\n          - path: ems/p/settings.cfg\n            content: private-content\n            encoding: utf-8\n"
	if err := os.WriteFile(filepath.Join(dataPath, logic.BackupFileName), []byte(data), 0644); err != nil {
		t.Fatal(err)
	}
	for _, role := range []string{"guest", "admin"} {
		r := gin.New()
		r.Use(func(c *gin.Context) { c.Set("role", role) })
		r.POST("/detail", GetBackupPluginsDetail)
		req := httptest.NewRequest(http.MethodPost, "/detail", strings.NewReader(url.Values{"name": {"backup"}}.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatal(w.Body.String())
		}
		if strings.Contains(w.Body.String(), "private-content") != (role == "admin") || strings.Contains(w.Body.String(), "private-cvar") != (role == "admin") {
			t.Fatalf("unexpected %s visibility: %s", role, w.Body.String())
		}
	}
}

func TestUnifiedPluginConfigHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("L4D2_RCON_URL", "")
	t.Setenv("L4D2_RCON_PASSWORD", "")
	store, game := t.TempDir(), t.TempDir()
	t.Setenv(logic.PluginStorePathEnv, store)
	old := consts.GamePath
	consts.GamePath = game
	t.Cleanup(func() { consts.GamePath = old })
	const path = "cfg/sourcemod/demo.cfg"
	p := filepath.Join(store, "Demo", "left4dead2", path)
	if err := os.MkdirAll(filepath.Dir(p), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte("health 12\n"), 0644); err != nil {
		t.Fatal(err)
	}
	for _, raw := range []string{"a.ini", "b.ini"} {
		if err := os.WriteFile(filepath.Join(filepath.Dir(p), raw), []byte("[settings]"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := logic.EnablePlugin("Demo"); err != nil {
		t.Fatal(err)
	}
	role := "admin"
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("role", role) })
	router.POST("/plugins/config", GetPluginConfig)
	router.POST("/plugins/config/update", UpdatePluginConfig)
	router.POST("/plugins/config/exec", ExecPluginConfig)
	router.POST("/plugins/text-config/list", ListPluginTextConfigs)
	router.POST("/plugins/text-config/read", ReadPluginTextConfig)
	router.POST("/plugins/text-config/update", UpdatePluginTextConfig)
	call := func(route string, payload any, status int) []byte {
		t.Helper()
		body, _ := json.Marshal(payload)
		mime := "application/json"
		if route == "config" {
			body = []byte("name=Demo")
			if filter, ok := payload.(string); ok {
				body = append(body, []byte("&path="+filter)...)
			}
			mime = "application/x-www-form-urlencoded"
		}
		req := httptest.NewRequest(http.MethodPost, "/plugins/"+route, bytes.NewReader(body))
		req.Header.Set("Content-Type", mime)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status {
			t.Fatalf("%s %s = %d, want %d, body=%s", role, route, w.Code, status, w.Body.String())
		}
		return w.Body.Bytes()
	}
	for _, role = range []string{"guest", "map_uploader", ""} {
		if role != "guest" {
			call("config", nil, 403)
		}
		for _, route := range []string{"config/update", "config/exec", "text-config/list", "text-config/read", "text-config/update"} {
			call(route, nil, 403)
		}
	}
	role = "admin"
	var files []logic.PluginConfigFile
	if err := json.Unmarshal(call("config", nil, 200), &files); err != nil || len(files) != 1 || files[0].Path != path || !files[0].Executable || files[0].Revision == "" {
		t.Fatal(files, err)
	}
	if got := string(call("config", "cfg/sourcemod/a.ini", 200)); got != "[]" {
		t.Fatal(got)
	}
	call("config", "cfg/server.cfg", 403)
	var raw []logic.PluginTextFile
	if err := json.Unmarshal(call("text-config/list", map[string]string{"name": "Demo", "path": "cfg/sourcemod/b.ini"}, 200), &raw); err != nil || len(raw) != 1 || raw[0].Path != "cfg/sourcemod/b.ini" {
		t.Fatal(err, raw)
	}
	body := map[string]any{"name": "Demo", "path": path, "expected_revision": files[0].Revision}
	call("config/update", map[string]any{"config_name": "demo.cfg", "updates": map[string]string{"health": "10"}}, 400)
	call("text-config/update", body, 400)
	body["content"] = "exec server.cfg"
	call("text-config/update", body, 403)
	for _, bad := range []map[string]any{{"health": nil}, {"health": "1\nexit"}, {"unknown": "1"}} {
		body["updates"] = bad
		call("config/update", body, 400)
	}
	body["updates"] = map[string]string{"health": ""}
	call("config/update", body, 200)
	call("config/update", body, 409)
	call("config/exec", map[string]string{"plugin_name": "Demo", "config_name": "demo.cfg"}, 400)
	call("config/exec", map[string]string{"plugin_name": "Demo", "config_name": "demo.cfg", "expected_revision": files[0].Revision}, 409)
	if data, err := os.ReadFile(filepath.Join(game, path)); err != nil || string(data) != "health \"\"\n" {
		t.Fatal(err, string(data))
	}
	t.Run("only admins can inspect a shared CFG as raw text", func(t *testing.T) {
		body := map[string]any{"name": "Demo", "path": path}
		call("text-config/read", body, 403) // Still an exclusive key/value file.
		second := filepath.Join(store, "Second", "left4dead2", path)
		if err := os.MkdirAll(filepath.Dir(second), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(second, []byte("health 42\n"), 0644); err != nil {
			t.Fatal(err)
		}
		if err := logic.EnablePlugin("Second"); err != nil {
			t.Fatal(err)
		}
		const live = "health 73\n"
		if err := os.WriteFile(filepath.Join(game, path), []byte(live), 0644); err != nil {
			t.Fatal(err)
		}
		for _, role = range []string{"guest", "map_uploader", ""} {
			if bytes.Contains(call("text-config/read", body, 403), []byte("health")) {
				t.Fatal("shared content disclosed to non-admin")
			}
		}
		role = "admin"
		if string(call("config", path, 200)) != "[]" || bytes.Contains(call("text-config/list", body, 200), []byte("health")) {
			t.Fatal("shared content disclosed in a list response")
		}
		var doc logic.PluginTextConfig
		if err := json.Unmarshal(call("text-config/read", body, 200), &doc); err != nil || doc.Content != live ||
			doc.Path != path || doc.Editable || doc.Revision != "" || doc.Error == "" || len(doc.SharedBy) != 1 || doc.SharedBy[0] != "Second" {
			t.Fatalf("shared document: %+v, %v", doc, err)
		}
		body["expected_revision"] = files[0].Revision
		body["content"] = "health 74\n"
		body["updates"] = map[string]string{"health": "74"}
		call("text-config/update", body, 403)
		call("config/update", body, 403)
		call("config/exec", map[string]string{"plugin_name": "Demo", "config_name": "demo.cfg", "expected_revision": files[0].Revision}, 404)
	})
}

func TestTemporaryPluginConfigHTTP(t *testing.T) {
	gin.SetMode(gin.TestMode)
	auth := setupAuthControllerStore(t)
	guest, err := auth.Create(logic.CreateAuthCodeRequest{AccessType: logic.AuthAccessTemporary})
	if err != nil {
		t.Fatal(err)
	}
	maps, err := auth.Create(logic.CreateAuthCodeRequest{AccessType: logic.AuthAccessMapUpload})
	if err != nil {
		t.Fatal(err)
	}
	store, game := t.TempDir(), t.TempDir()
	t.Setenv(logic.PluginStorePathEnv, store)
	old := consts.GamePath
	consts.GamePath = game
	t.Cleanup(func() { consts.GamePath = old })
	t.Setenv("L4D2_RCON_URL", "")
	const top = "cfg/sourcemod/demo.cfg"
	const preset = "cfg/sourcemod/presets/demo.cfg"
	const raw = "cfg/sourcemod/commands.cfg"
	const shared = "cfg/sourcemod/shared.cfg"
	for name, files := range map[string]map[string]string{
		"Demo":  {top: "health 1\n", preset: "private_preset 9\n", raw: "private_raw 1\nprivate_raw 2\n", shared: "private_shared 2\n"},
		"Other": {shared: "private_shared 2\n"},
		"NUT":   {"scripts/vscripts/game.nut": "inert", "cfg/sourcemod/nut.cfg": "private_nut 3\n"},
	} {
		for p, content := range files {
			f := filepath.Join(store, name, "left4dead2", p)
			if err := os.MkdirAll(filepath.Dir(f), 0755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(f, []byte(content), 0644); err != nil {
				t.Fatal(err)
			}
		}
		if err := logic.EnablePlugin(name); err != nil {
			t.Fatal(err)
		}
	}
	router := gin.New()
	router.Use(middlewares.Auth())
	router.POST("/plugins/list", GetPlugins)
	router.POST("/plugins/config", GetPluginConfig)
	router.POST("/rcon", Rcon)
	post := func(key, route, name, p string, status int) []byte {
		t.Helper()
		form := url.Values{"name": {name}, "path": {p}, "role": {"admin"}, "config_access": {"manage"}}
		if route == "/rcon" {
			form.Set("cmd", `sm_cvar health "8"`)
			form.Set("plugin_name", name)
			form.Set("expected_revision", "stale")
		}
		req := httptest.NewRequest(http.MethodPost, route, strings.NewReader(form.Encode()))
		req.Header.Set("Authorization", "Bearer "+key)
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		if w.Code != status || (key == guest.Code && strings.Contains(w.Body.String(), "private_")) {
			t.Fatalf("%s %s: %d, %s", route, p, w.Code, w.Body.String())
		}
		return w.Body.Bytes()
	}
	for _, route := range []string{"/plugins/list", "/plugins/config", "/rcon"} {
		post(maps.Code, route, "Demo", top, 403)
	}
	for _, key := range []string{logic.AdministratorPassword(), guest.Code} {
		var plugins []logic.Plugin
		if err := json.Unmarshal(post(key, "/plugins/list", "", "", 200), &plugins); err != nil || len(plugins) != 3 {
			t.Fatal(err, plugins)
		}
		for _, plugin := range plugins {
			want := logic.PluginConfigManage
			if key == guest.Code {
				want = logic.PluginConfigNone
				if plugin.Name == "Demo" {
					want = logic.PluginConfigTemporary
				}
			}
			if plugin.ConfigAccess != want || plugin.HasConfig != (want != logic.PluginConfigNone) {
				t.Fatalf("wrong access: %+v, expected %s", plugin, want)
			}
		}
	}
	for _, target := range []string{"", top} {
		var cfgs []logic.PluginConfigFile
		if err := json.Unmarshal(post(guest.Code, "/plugins/config", "Demo", target, 200), &cfgs); err != nil ||
			len(cfgs) != 1 || cfgs[0].Path != top || cfgs[0].Executable || cfgs[0].Revision == "" || cfgs[0].Cvars[0].Value != "1" {
			t.Fatalf("guest list: %+v, %v", cfgs, err)
		}
	}
	for _, route := range []string{"/plugins/config", "/rcon"} {
		for _, p := range []string{preset, raw, shared, "cfg/sourcemod/other.cfg", "cfg/sourcemod/../demo.cfg", "cfg/server.cfg"} {
			post(guest.Code, route, "Demo", p, 403)
		}
		post(guest.Code, route, "NUT", "cfg/sourcemod/nut.cfg", 403)
		post(guest.Code, route, "Other", shared, 403)
	}
	post(guest.Code, "/plugins/config", "Other", "", 403)
	post(guest.Code, "/plugins/config", "NUT", "", 403)
	if _, err := auth.Revoke(guest.ID); err != nil {
		t.Fatal(err)
	}
	post(guest.Code, "/plugins/config", "Demo", top, 401)
}
