package controller

import (
	"bytes"
	"encoding/json"
	"l4d2-manager-next/consts"
	"l4d2-manager-next/logic"
	"l4d2-manager-next/middlewares"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestGameBanPersistenceBlockIsHiddenFromServerCustomConfig(t *testing.T) {
	oldGamePath := consts.GamePath
	gamePath := t.TempDir()
	consts.GamePath = gamePath
	t.Cleanup(func() { consts.GamePath = oldGamePath })
	cfgDir := filepath.Join(gamePath, "cfg")
	if err := os.MkdirAll(cfgDir, 0755); err != nil {
		t.Fatal(err)
	}
	content := strings.Join([]string{
		"hostname test",
		`rcon_password "do-not-leak"`,
		`sv_password "also-secret"`,
		logic.GameBanConfigMarker,
		"exec banned_user.cfg",
		"exec banned_ip.cfg",
		"",
		CustomConfigMarker,
		"sm_cvar custom_value 1",
		"",
	}, "\n")
	configPath := filepath.Join(cfgDir, "server.cfg")
	if err := os.WriteFile(configPath, []byte(content), 0644); err != nil {
		t.Fatal(err)
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.POST("/server-config/get", GetServerConfig)
	request := httptest.NewRequest(http.MethodPost, "/server-config/get", nil)
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", recorder.Code, recorder.Body.String())
	}
	var response ServerConfigResponse
	if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	if len(response.CustomConfig) != 1 || response.CustomConfig[0] != "sm_cvar custom_value 1" {
		t.Fatalf("custom config = %#v", response.CustomConfig)
	}
	if strings.Contains(response.FixedConfig, "do-not-leak") || strings.Contains(response.FixedConfig, "also-secret") {
		t.Fatalf("fixed config leaked a password: %s", response.FixedConfig)
	}
	if !strings.Contains(response.FixedConfig, `rcon_password "********"`) || !strings.Contains(response.FixedConfig, logic.GameBanConfigMarker) {
		t.Fatalf("fixed config was not redacted/preserved: %s", response.FixedConfig)
	}

	router = gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("role", "admin")
		c.Next()
	})
	router.POST("/server-config/update", UpdateServerConfig)
	updateBody := []byte(`{"hidden":false,"lobby_connect_only":false,"steam_group":"","custom_config":["sm_cvar changed 1"]}`)
	request = httptest.NewRequest(http.MethodPost, "/server-config/update", bytes.NewReader(updateBody))
	request.Header.Set("Content-Type", "application/json")
	recorder = httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("update status = %d; body=%s", recorder.Code, recorder.Body.String())
	}
	updated, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	updatedText := string(updated)
	if !strings.Contains(updatedText, logic.GameBanConfigMarker) || strings.Index(updatedText, logic.GameBanConfigMarker) > strings.Index(updatedText, CustomConfigMarker) {
		t.Fatalf("game ban block was not preserved before custom config:\n%s", updatedText)
	}
}

func TestGetServerConfigMasksSteamGroupForGuest(t *testing.T) {
	oldGamePath := consts.GamePath
	gamePath := t.TempDir()
	consts.GamePath = gamePath
	t.Cleanup(func() { consts.GamePath = oldGamePath })
	cfgDir := filepath.Join(gamePath, "cfg")
	if err := os.MkdirAll(cfgDir, 0755); err != nil {
		t.Fatal(err)
	}
	const steamGroup = "123456789"
	if err := os.WriteFile(
		filepath.Join(cfgDir, "server.cfg"),
		[]byte(`sv_steamgroup "`+steamGroup+`"`+"\n"),
		0644,
	); err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		role string
		want string
	}{
		{name: "guest is masked", role: "guest", want: serverConfigValueMask},
		{name: "admin sees value", role: "admin", want: steamGroup},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			router := gin.New()
			router.Use(func(c *gin.Context) {
				c.Set("role", test.role)
				c.Next()
			})
			router.POST("/server-config/get", GetServerConfig)
			request := httptest.NewRequest(http.MethodPost, "/server-config/get", nil)
			recorder := httptest.NewRecorder()
			router.ServeHTTP(recorder, request)
			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d; body=%s", recorder.Code, recorder.Body.String())
			}

			var response ServerConfigResponse
			if err := json.Unmarshal(recorder.Body.Bytes(), &response); err != nil {
				t.Fatal(err)
			}
			if response.SteamGroup != test.want {
				t.Fatalf("steam_group = %q, want %q", response.SteamGroup, test.want)
			}
			if test.role != "admin" && strings.Contains(recorder.Body.String(), steamGroup) {
				t.Fatalf("guest response leaked Steam group: %s", recorder.Body.String())
			}
		})
	}
}

func TestServerConfigSteamGroupRoundTrip(t *testing.T) {
	store := setupAuthControllerStore(t)
	guest, err := store.Create(logic.CreateAuthCodeRequest{})
	if err != nil {
		t.Fatal(err)
	}
	oldGamePath := consts.GamePath
	consts.GamePath = t.TempDir()
	t.Cleanup(func() { consts.GamePath = oldGamePath })
	cfgDir := filepath.Join(consts.GamePath, "cfg")
	if err := os.MkdirAll(cfgDir, 0755); err != nil {
		t.Fatal(err)
	}
	configNames := []string{"server.cfg", "server.cfg.30tick", "server.cfg.60tick", "server.cfg.100tick", "server.cfg.128tick"}
	for _, name := range configNames {
		if err := os.WriteFile(filepath.Join(cfgDir, name), []byte("hostname "+name+"\n"), 0644); err != nil {
			t.Fatal(err)
		}
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	serverConfig := router.Group("/server-config", middlewares.Auth())
	serverConfig.POST("/get", GetServerConfig)
	serverConfig.POST("/update", UpdateServerConfig)
	admin := logic.AdministratorPassword()
	request := func(path, credential string, payload any, wantStatus int) *httptest.ResponseRecorder {
		t.Helper()
		var body []byte
		if payload != nil {
			var err error
			body, err = json.Marshal(payload)
			if err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequest(http.MethodPost, "/server-config/"+path, bytes.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Authorization", "Bearer "+credential)
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != wantStatus {
			t.Fatalf("%s: status %d, want %d, body %s", path, response.Code, wantStatus, response.Body)
		}
		return response
	}
	read := func(credential, want string) ServerConfigResponse {
		t.Helper()
		raw := request("get", credential, nil, http.StatusOK)
		var response ServerConfigResponse
		if err := json.Unmarshal(raw.Body.Bytes(), &response); err != nil {
			t.Fatal(err)
		}
		if response.SteamGroup != want {
			t.Fatalf("steam_group = %q, want %q", response.SteamGroup, want)
		}
		if credential == guest.Code {
			for _, id := range []string{"12345", "67890"} {
				if strings.Contains(raw.Body.String(), id) {
					t.Fatalf("guest response leaked Steam group %s", id)
				}
			}
		}
		return response
	}
	checkFiles := func(wantDirective string) {
		t.Helper()
		for _, name := range configNames {
			content, err := os.ReadFile(filepath.Join(cfgDir, name))
			if err != nil {
				t.Fatal(err)
			}
			var found string
			for _, line := range strings.Split(string(content), "\n") {
				if strings.HasPrefix(line, "sv_steamgroup ") {
					if found != "" {
						t.Fatalf("%s contains duplicate sv_steamgroup directives", name)
					}
					found = line
				}
			}
			if found != wantDirective {
				t.Fatalf("%s: directive = %q, want %q", name, found, wantDirective)
			}
		}
	}

	const groups = "0067890,12345,0067890"
	const directive = `sv_steamgroup "` + groups + `"`
	read(admin, "")
	request("update", admin, map[string]string{"steam_group": "  0067890  , 12345, 0067890 "}, http.StatusOK)
	checkFiles(directive)
	current := read(admin, groups)
	read(guest.Code, serverConfigValueMask)

	before := make(map[string][]byte)
	for _, name := range configNames {
		content, err := os.ReadFile(filepath.Join(cfgDir, name))
		if err != nil {
			t.Fatal(err)
		}
		before[name] = content
	}
	const formatError = "Steam 组 ID 格式无效，请输入数字 ID，多个 ID 用英文逗号分隔，留空可清除"
	for _, invalid := range []any{
		"12，34", "１２３", "12.34", "12;34", "12a", "+12", "1 2",
		",12", "12,", "12,,34", "12,  ,34", "\t", "12,\t34", "12\n", "12\r\n", "\u00a012",
		nil, 123, true, []string{"12"},
	} {
		response := request("update", admin, map[string]any{"steam_group": invalid, "hidden": true}, http.StatusBadRequest)
		if response.Body.String() != formatError {
			t.Fatalf("steam_group %#v: got error %q, want %q", invalid, response.Body, formatError)
		}
		for _, name := range configNames {
			got, err := os.ReadFile(filepath.Join(cfgDir, name))
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, before[name]) {
				t.Fatalf("steam_group %#v changed %s", invalid, name)
			}
		}
	}

	// The page resends the fetched configuration when only the matching switch changes.
	form := map[string]any{
		"hidden":             current.Hidden,
		"lobby_connect_only": true,
		"steam_group":        current.SteamGroup,
		"custom_config":      current.CustomConfig,
	}
	request("update", admin, form, http.StatusOK)
	if !read(admin, groups).LobbyConnectOnly {
		t.Fatal("matching switch did not change")
	}
	checkFiles(directive)
	read(guest.Code, serverConfigValueMask)

	form["steam_group"] = "12345"
	request("update", admin, form, http.StatusOK)
	read(admin, "12345")
	read(guest.Code, serverConfigValueMask)
	checkFiles("sv_steamgroup \"12345\"")

	for _, clear := range []map[string]string{{"steam_group": "   "}, {"steam_group": ""}, {}} {
		request("update", admin, form, http.StatusOK)
		request("update", admin, clear, http.StatusOK)
		read(admin, "")
		read(guest.Code, "")
		checkFiles("")
	}
}

func TestUpdateServerConfigNormalizesCommentsAndSyncsTickFiles(t *testing.T) {
	oldGamePath := consts.GamePath
	gamePath := t.TempDir()
	consts.GamePath = gamePath
	t.Cleanup(func() { consts.GamePath = oldGamePath })
	cfgDir := filepath.Join(gamePath, "cfg")
	if err := os.MkdirAll(cfgDir, 0755); err != nil {
		t.Fatal(err)
	}

	files := map[string]string{
		"server.cfg":         "sm_cvar sv_minrate 60000",
		"server.cfg.60tick":  "sm_cvar sv_minrate 60000",
		"server.cfg.100tick": "sm_cvar sv_minrate 100000",
	}
	for name, fixedLine := range files {
		content := fixedLine + "\n\n" + CustomConfigMarker + "\nsm_cvar old 1\n"
		if err := os.WriteFile(filepath.Join(cfgDir, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("role", "admin")
		c.Next()
	})
	router.POST("/server-config/update", UpdateServerConfig)
	body := []byte(`{"hidden":true,"lobby_connect_only":false,"steam_group":"","custom_config":["// 第一行","// 第二行","sm_cvar changed \"http://example.com/a//b\" // 行尾"]}`)
	request := httptest.NewRequest(http.MethodPost, "/server-config/update", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d; body=%s", recorder.Code, recorder.Body.String())
	}

	wantCustom := "// 第一行\n// 第二行\n// 行尾\nsm_cvar changed \"http://example.com/a//b\""
	for name, fixedLine := range files {
		updated, err := os.ReadFile(filepath.Join(cfgDir, name))
		if err != nil {
			t.Fatal(err)
		}
		text := string(updated)
		if !strings.Contains(text, fixedLine) || !strings.Contains(text, wantCustom) {
			t.Fatalf("%s was not preserved/synced:\n%s", name, text)
		}
		if strings.Contains(text, "sm_cvar old 1") {
			t.Fatalf("%s retained old custom config:\n%s", name, text)
		}
	}
}

func TestUpdateServerConfigRejectsTrailingCommentsBeforeWriting(t *testing.T) {
	oldGamePath := consts.GamePath
	gamePath := t.TempDir()
	consts.GamePath = gamePath
	t.Cleanup(func() { consts.GamePath = oldGamePath })
	cfgDir := filepath.Join(gamePath, "cfg")
	if err := os.MkdirAll(cfgDir, 0755); err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(cfgDir, "server.cfg")
	original := "hostname unchanged\n"
	if err := os.WriteFile(configPath, []byte(original), 0644); err != nil {
		t.Fatal(err)
	}

	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set("role", "admin")
		c.Next()
	})
	router.POST("/server-config/update", UpdateServerConfig)
	body := []byte(`{"hidden":false,"lobby_connect_only":false,"steam_group":"","custom_config":["sm_cvar value 1","// 末尾注释"]}`)
	request := httptest.NewRequest(http.MethodPost, "/server-config/update", bytes.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("status = %d; body=%s", recorder.Code, recorder.Body.String())
	}
	updated, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	if string(updated) != original {
		t.Fatalf("config changed after validation error:\n%s", updated)
	}
}
