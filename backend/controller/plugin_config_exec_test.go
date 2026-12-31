package controller

import (
	"encoding/json"
	"errors"
	"l4d2-manager-next/logic"
	"l4d2-manager-next/middlewares"
	"l4d2-manager-next/model"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestExecPluginConfigPermissionAndResponse(t *testing.T) {
	gin.SetMode(gin.TestMode)
	originalExec, originalAudit := execPluginConfig, enqueueAuditLog
	t.Cleanup(func() { execPluginConfig, enqueueAuditLog = originalExec, originalAudit })
	const body = `{"plugin_name":"Example","config_name":"mode options.cfg","expected_revision":"id","updates":{"example":"unsaved"}}`
	for _, tc := range []struct {
		name, role, body string
		err              error
		status           int
		wantCalls        int
	}{
		{"guest", middlewares.RoleGuest, body, nil, http.StatusForbidden, 0},
		{"missing-name", middlewares.RoleAdmin, `{"config_name":"mode options.cfg"}`, nil, http.StatusBadRequest, 0},
		{"missing-version", middlewares.RoleAdmin, `{"plugin_name":"Example","config_name":"mode options.cfg"}`, nil, http.StatusBadRequest, 0},
		{"stale", middlewares.RoleAdmin, body, logic.ErrPluginConfigConflict, http.StatusConflict, 1},
		{"success", middlewares.RoleAdmin, body, nil, http.StatusOK, 1},
		{"invalid", middlewares.RoleAdmin, body, logic.ErrInvalidPluginConfigExec, http.StatusBadRequest, 1},
		{"missing", middlewares.RoleAdmin, body, logic.ErrPluginConfigExecUnavailable, http.StatusNotFound, 1},
		{"busy", middlewares.RoleAdmin, body, logic.ErrPluginOperationBusy, http.StatusConflict, 1},
		{"transport", middlewares.RoleAdmin, body, logic.ErrPluginConfigExecRCON, http.StatusBadGateway, 1},
		{"refused", middlewares.RoleAdmin, body, logic.ErrPluginConfigExecRefused, http.StatusBadGateway, 1},
		{"internal", middlewares.RoleAdmin, body, errors.New("internal"), http.StatusInternalServerError, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var audits []model.AuditLog
			enqueueAuditLog = func(entry model.AuditLog) { audits = append(audits, entry) }
			calls := 0
			execPluginConfig = func(pluginName, fileName, revision string) (string, error) {
				calls++
				if pluginName != "Example" || fileName != "mode options.cfg" || revision != "id" {
					t.Errorf("unexpected identifiers: %q / %q", pluginName, fileName)
				}
				return "output from server", tc.err
			}
			router := gin.New()
			router.Use(func(c *gin.Context) { c.Set("role", tc.role) })
			router.POST("/plugins/config/exec", ExecPluginConfig)
			request := httptest.NewRequest(http.MethodPost, "/plugins/config/exec", strings.NewReader(tc.body))
			request.Header.Set("Content-Type", "application/json")
			response := httptest.NewRecorder()
			router.ServeHTTP(response, request)
			if response.Code != tc.status || calls != tc.wantCalls || len(audits) != tc.wantCalls {
				t.Fatalf("response status = %d, want %d; calls = %d, audits = %d: %s",
					response.Code, tc.status, calls, len(audits), response.Body.String())
			}
			if tc.status == http.StatusOK {
				var output struct{ Output string }
				if err := json.Unmarshal(response.Body.Bytes(), &output); err != nil || output.Output != "output from server" {
					t.Errorf("response = %s, error = %v", response.Body.String(), err)
				}
			}
			for _, audit := range audits {
				if audit.Success != (tc.status == http.StatusOK) ||
					audit.Detail != `临时执行插件配置 "Example" "mode options.cfg"` {
					t.Errorf("unexpected audit: %+v", audit)
				}
			}
		})
	}
}
