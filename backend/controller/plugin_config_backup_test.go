package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"l4d2-manager-next/logic"
	"l4d2-manager-next/middlewares"

	"github.com/gin-gonic/gin"
)

func TestPluginConfigBackupRoutesRequireAdmin(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("role", middlewares.RoleGuest) })
	router.POST("/candidates", ListPluginConfigBackupCandidates)
	router.POST("/list", ListPluginConfigBackups)
	router.POST("/create", CreatePluginConfigBackup)
	router.POST("/detail", GetPluginConfigBackup)
	router.POST("/targets", ListPluginConfigBackupTargets)
	router.POST("/preview", PreviewPluginConfigBackup)
	router.POST("/apply", ApplyPluginConfigBackup)
	router.POST("/delete", DeletePluginConfigBackup)
	for _, route := range router.Routes() {
		request := httptest.NewRequest(http.MethodPost, route.Path, strings.NewReader(`{}`))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != http.StatusForbidden {
			t.Errorf("guest POST %s = %d, want 403", route.Path, response.Code)
		}
	}
}

func TestPluginConfigBackupRestoreRequiresExplicitTarget(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv(logic.PluginStorePathEnv, t.TempDir())
	router := gin.New()
	router.Use(func(c *gin.Context) { c.Set("role", middlewares.RoleAdmin) })
	router.POST("/preview", PreviewPluginConfigBackup)
	router.POST("/apply", ApplyPluginConfigBackup)
	const id = `"id":"5f2279cb-2971-45e7-a3ab-d5b664ad5826"`
	const target = `"target":{"plugin_name":"P","deployment_id":"2f480b84-e978-4c60-97fe-ac5452e092f1"}`
	const token = `"preview_token":"0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"`
	for _, tt := range []struct {
		path string
		body string
		want int
	}{
		{"/preview", "{" + id + "}", http.StatusBadRequest},
		{"/preview", "{" + id + "," + target + "}", http.StatusNotFound},
		{"/apply", "{" + id + "," + token + "}", http.StatusBadRequest},
		{"/apply", "{" + id + "," + target + "}", http.StatusBadRequest},
		{"/apply", "{" + target + "," + token + "}", http.StatusBadRequest},
		{"/apply", "{" + id + "," + target + "," + token + "}", http.StatusNotFound},
	} {
		request := httptest.NewRequest(http.MethodPost, tt.path, strings.NewReader(tt.body))
		request.Header.Set("Content-Type", "application/json")
		response := httptest.NewRecorder()
		router.ServeHTTP(response, request)
		if response.Code != tt.want {
			t.Errorf("POST %s %s = %d, want %d: %s", tt.path, tt.body, response.Code, tt.want, response.Body.String())
		}
	}
}
