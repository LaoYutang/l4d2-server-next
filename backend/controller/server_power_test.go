package controller

import (
	"context"
	"errors"
	"l4d2-manager-next/logic"
	"l4d2-manager-next/middlewares"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestServerPowerEndpoints(t *testing.T) {
	// Harmless exit-only shell commands and an unset RCON address keep the test isolated.
	t.Setenv("L4D2_START_CMD", "exit 0")
	t.Setenv("L4D2_STOP_CMD", "exit 0")
	t.Setenv("L4D2_RCON_URL", "")
	request := func(role, method, path, body string) *httptest.ResponseRecorder {
		router := gin.New()
		router.Use(func(c *gin.Context) { c.Set("role", role) })
		router.GET("/server/power/capabilities", GetServerPowerCapabilities)
		router.POST("/server/start", StartServer)
		router.POST("/server/stop", StopServer)
		router.POST("/restart", Restart)

		response := httptest.NewRecorder()
		router.ServeHTTP(response, httptest.NewRequest(method, path, strings.NewReader(body)))
		return response
	}

	for _, role := range []string{middlewares.RoleGuest, middlewares.RoleMapUploader} {
		for _, action := range []string{"start", "stop"} {
			response := request(role, http.MethodPost, "/server/"+action, "")
			if response.Code != http.StatusForbidden {
				t.Fatalf("%s %s = %d, want forbidden", role, action, response.Code)
			}
		}
		response := request(role, http.MethodGet, "/server/power/capabilities", "")
		if response.Code != http.StatusForbidden {
			t.Fatalf("%s capability = %d, want forbidden", role, response.Code)
		}
	}

	capabilities := request(middlewares.RoleAdmin, http.MethodGet, "/server/power/capabilities", "")
	if capabilities.Code != http.StatusOK || capabilities.Body.String() != `{"supported":true}` {
		t.Fatalf("admin capability = %d %s", capabilities.Code, capabilities.Body)
	}
	start := request(middlewares.RoleAdmin, http.MethodPost, "/server/start", "")
	stop := request(middlewares.RoleAdmin, http.MethodPost, "/server/stop", "")
	if start.Code != http.StatusOK || start.Body.String() != "启动指令已发送" ||
		stop.Code != http.StatusOK || stop.Body.String() != "停止指令已发送" {
		t.Fatalf("start = %d %s; stop = %d %s", start.Code, start.Body, stop.Code, stop.Body)
	}

	rejectedBody := request(middlewares.RoleAdmin, http.MethodPost, "/server/start", `{"command":"untrusted"}`)
	rejectedQuery := request(middlewares.RoleAdmin, http.MethodPost, "/server/stop?command=untrusted", "")
	if rejectedBody.Code != http.StatusBadRequest || rejectedQuery.Code != http.StatusBadRequest {
		t.Fatalf("unexpected payload codes: %d, %d", rejectedBody.Code, rejectedQuery.Code)
	}

	if err := logic.WithServerPowerOperation(func() error {
		for _, path := range []string{"/server/start", "/server/stop", "/restart"} {
			response := request(middlewares.RoleAdmin, http.MethodPost, path, "")
			if response.Code != http.StatusConflict {
				t.Errorf("%s while another operation is running = %d, want conflict", path, response.Code)
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	t.Setenv("L4D2_STOP_CMD", "")
	capabilities = request(middlewares.RoleAdmin, http.MethodGet, "/server/power/capabilities", "")
	start = request(middlewares.RoleAdmin, http.MethodPost, "/server/start", "")
	if capabilities.Body.String() != `{"supported":false}` || start.Code != http.StatusConflict {
		t.Fatalf("partial config: capability = %s, start = %d", capabilities.Body, start.Code)
	}

	t.Setenv("L4D2_RESTART_CMD", "exit 0")
	t.Setenv("L4D2_RESTART_BY_RCON", "true")
	restart := request(middlewares.RoleGuest, http.MethodPost, "/restart", "")
	if restart.Code != http.StatusInternalServerError || !strings.Contains(restart.Body.String(), "未配置RCON") {
		t.Fatalf("RCON restart priority = %d %s", restart.Code, restart.Body)
	}
	t.Setenv("L4D2_RESTART_BY_RCON", "false")
	restart = request(middlewares.RoleGuest, http.MethodPost, "/restart", "")
	if restart.Code != http.StatusOK || !strings.Contains(restart.Body.String(), "重启成功") {
		t.Fatalf("existing guest restart = %d %s", restart.Code, restart.Body)
	}
}

func TestServerPowerReportsCommandSent(t *testing.T) {
	for _, action := range []string{"启动", "停止"} {
		response := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(response)
		c.Request = httptest.NewRequest(http.MethodPost, "/server/start", nil)
		c.Set("role", middlewares.RoleAdmin)
		changeServerPower(c, action, func(context.Context) error { return nil })
		if response.Code != http.StatusOK || response.Body.String() != action+"指令已发送" {
			t.Fatalf("%s response = %d %s", action, response.Code, response.Body)
		}
	}
}

func TestServerPowerErrorsExposeOnlySafeMessages(t *testing.T) {
	for _, test := range []struct {
		err    error
		status int
	}{
		{logic.ErrServerPowerTimeout, http.StatusGatewayTimeout},
		{errors.New("private subprocess details"), http.StatusInternalServerError},
	} {
		response := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(response)
		c.Request = httptest.NewRequest(http.MethodPost, "/server/start", nil)
		c.Set("role", middlewares.RoleAdmin)
		changeServerPower(c, "启动", func(context.Context) error { return test.err })
		if response.Code != test.status || strings.Contains(response.Body.String(), "private") {
			t.Fatalf("response = %d %s, want safe status %d", response.Code, response.Body, test.status)
		}
	}
}
