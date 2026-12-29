package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"l4d2-manager-next/db"
	"l4d2-manager-next/logic"
	"l4d2-manager-next/middlewares"
	"l4d2-manager-next/model"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestThreadMonitorEndpoints(t *testing.T) {
	originalGet, originalStart, originalStop, originalAudit := getThreadMonitor, startThreadMonitor, stopThreadMonitor, enqueueAuditLog
	t.Cleanup(func() {
		getThreadMonitor, startThreadMonitor, stopThreadMonitor, enqueueAuditLog = originalGet, originalStart, originalStop, originalAudit
	})

	const id = "46f14466-4584-4c30-a345-a9b94e9d9cd2"
	var action, taskID string
	var afterSeq int
	var operationErr error
	var audits []model.AuditLog
	enqueueAuditLog = func(item model.AuditLog) { audits = append(audits, item) }
	snapshot := logic.ThreadMonitorSnapshot{Supported: true, TaskID: id, Status: "running"}
	getThreadMonitor = func(task string, after int) (logic.ThreadMonitorSnapshot, error) {
		action, taskID, afterSeq = "status", task, after
		return snapshot, operationErr
	}
	startThreadMonitor = func() (logic.ThreadMonitorSnapshot, error) {
		action = "start"
		return snapshot, operationErr
	}
	stopThreadMonitor = func(task string) (logic.ThreadMonitorSnapshot, error) {
		action, taskID = "stop", task
		return snapshot, operationErr
	}

	router := gin.New()
	var role string
	router.Use(func(c *gin.Context) { c.Set("role", role) })
	router.POST("/monitor/thread/status", GetThreadMonitorStatus)
	router.POST("/monitor/thread/start", StartThreadMonitor)
	router.POST("/monitor/thread/stop", StopThreadMonitor)

	// Send the browser's actual request shape: either no body or FormData.
	request := func(path string, status int, pairs ...string) {
		t.Helper()
		action, taskID, afterSeq, audits = "", "", 0, nil
		var body bytes.Buffer
		form := multipart.NewWriter(&body)
		if len(pairs) > 0 {
			for i := 0; i < len(pairs); i += 2 {
				if err := form.WriteField(pairs[i], pairs[i+1]); err != nil {
					t.Fatal(err)
				}
			}
			if err := form.Close(); err != nil {
				t.Fatal(err)
			}
		}
		req := httptest.NewRequest(http.MethodPost, "/monitor/thread/"+path, &body)
		if len(pairs) > 0 {
			req.Header.Set("Content-Type", form.FormDataContentType())
		}
		response := httptest.NewRecorder()
		router.ServeHTTP(response, req)
		if response.Code != status || response.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s = %d %s, want %d and no-store", role, path, response.Code, response.Body, status)
		}
		if status == http.StatusBadRequest || status == http.StatusForbidden {
			if action != "" {
				t.Fatalf("rejected %s called %s", path, action)
			}
		}
		if status == http.StatusOK {
			var got logic.ThreadMonitorSnapshot
			if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil || got.TaskID != id || action != path {
				t.Fatalf("%s returned %s, action %q, error %v", path, response.Body, action, err)
			}
		}
		if strings.Contains(response.Body.String(), "private") {
			t.Fatal("internal error exposed")
		}
		if strings.HasPrefix(path, "status") {
			if len(audits) != 0 {
				t.Fatal("status should not write an audit record")
			}
		} else if len(audits) != 1 || audits[0].Success != (status == http.StatusOK) {
			t.Fatalf("%s audit = %+v", path, audits)
		}
	}

	for _, role = range []string{middlewares.RoleGuest, middlewares.RoleMapUploader} {
		request("status", http.StatusForbidden)
		request("start", http.StatusForbidden)
		request("stop", http.StatusForbidden, "task_id", id)
	}

	role = middlewares.RoleAdmin
	request("status", http.StatusOK)
	if taskID != "" || afterSeq != 0 {
		t.Fatal("empty status must recover the full current task")
	}
	request("start", http.StatusOK)
	request("status", http.StatusOK, "task_id", id, "after_seq", "300")
	if taskID != id || afterSeq != 300 {
		t.Fatalf("status cursor = %q, %d", taskID, afterSeq)
	}
	request("stop", http.StatusOK, "task_id", id)
	if taskID != id {
		t.Fatalf("stopped %q", taskID)
	}

	request("start?pid=7", http.StatusBadRequest)
	request("start", http.StatusBadRequest, "duration_seconds", "600")
	request("stop", http.StatusBadRequest)
	request("stop?task_id="+id, http.StatusBadRequest)
	request("stop", http.StatusBadRequest, "task_id", id, "after_seq", "0")
	request("stop", http.StatusBadRequest, "task_id", id, "task_id", id)
	request("stop", http.StatusBadRequest, "task_id", strings.ToUpper(id))
	request("status", http.StatusBadRequest, "task_id", "invalid")
	request("status", http.StatusBadRequest, "after_seq", "3")
	request("status", http.StatusBadRequest, "pid", "7")
	for _, bad := range []string{"", "-1", "0.5", "301", "65536"} {
		request("status", http.StatusBadRequest, "task_id", id, "after_seq", bad)
	}

	operationErr = fmt.Errorf("private: %w", logic.ErrThreadTaskNotFound)
	request("stop", http.StatusNotFound, "task_id", id)
	operationErr = logic.ErrThreadMonitorUnavailable
	request("start", http.StatusConflict)
	operationErr = errors.New("private")
	request("status", http.StatusInternalServerError)
}

func TestThreadMonitorBearerAuthorization(t *testing.T) {
	store := setupAuthControllerStore(t)
	guest, err := store.Create(logic.CreateAuthCodeRequest{AccessType: logic.AuthAccessTemporary})
	if err != nil {
		t.Fatal(err)
	}
	originalGet, originalStart, originalStop := getThreadMonitor, startThreadMonitor, stopThreadMonitor
	t.Cleanup(func() {
		getThreadMonitor, startThreadMonitor, stopThreadMonitor = originalGet, originalStart, originalStop
	})

	const id = "46f14466-4584-4c30-a345-a9b94e9d9cd2"
	calls := 0
	mock := func() (logic.ThreadMonitorSnapshot, error) {
		calls++
		return logic.ThreadMonitorSnapshot{TaskID: id, Status: "running"}, nil
	}
	getThreadMonitor = func(string, int) (logic.ThreadMonitorSnapshot, error) { return mock() }
	startThreadMonitor = mock
	stopThreadMonitor = func(string) (logic.ThreadMonitorSnapshot, error) { return mock() }

	router := gin.New()
	monitor := router.Group("/monitor", middlewares.Auth())
	monitor.POST("/thread/status", GetThreadMonitorStatus)
	monitor.POST("/thread/start", StartThreadMonitor)
	monitor.POST("/thread/stop", StopThreadMonitor)

	for _, test := range []struct {
		role, token           string
		wantStatus, wantCalls int
	}{
		{"anonymous", "", http.StatusUnauthorized, 0},
		{"guest", guest.Code, http.StatusForbidden, 0},
		{"admin", logic.AdministratorPassword(), http.StatusOK, 1},
	} {
		for _, action := range []string{"status", "start", "stop"} {
			calls = 0
			body := ""
			if action == "stop" {
				body = "task_id=" + id
			}
			req := httptest.NewRequest(http.MethodPost, "/monitor/thread/"+action, strings.NewReader(body))
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
			if test.token != "" {
				req.Header.Set("Authorization", "Bearer "+test.token)
			}
			response := httptest.NewRecorder()
			router.ServeHTTP(response, req)
			if response.Code != test.wantStatus || calls != test.wantCalls {
				t.Fatalf("%s %s: HTTP %d, sampler calls %d; want %d, %d",
					test.role, action, response.Code, calls, test.wantStatus, test.wantCalls)
			}
		}
	}
}

func TestThreadMonitorPlatformConfig(t *testing.T) {
	store := setupAuthControllerStore(t)
	guest, err := store.Create(logic.CreateAuthCodeRequest{AccessType: logic.AuthAccessTemporary})
	if err != nil {
		t.Fatal(err)
	}

	// Platform visibility must not depend on Docker, procfs, or game availability.
	t.Setenv("L4D2_RCON_URL", "")
	router := gin.New()
	monitor := router.Group("/monitor", middlewares.Auth())
	monitor.POST("/config", GetMonitorConfig)
	monitor.POST("/thread/start", StartThreadMonitor)
	post := func(path, token string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, nil)
		req.Header.Set("Authorization", "Bearer "+token)
		res := httptest.NewRecorder()
		router.ServeHTTP(res, req)
		return res
	}

	admin := logic.AdministratorPassword()
	for _, tc := range []struct {
		role, token string
		want        bool
	}{
		{"guest", guest.Code, false},
		{"admin", admin, runtime.GOOS == "linux"},
	} {
		res := post("/monitor/config", tc.token)
		var cfg map[string]bool
		if res.Code != http.StatusOK || json.Unmarshal(res.Body.Bytes(), &cfg) != nil {
			t.Fatalf("%s config: HTTP %d, %s", tc.role, res.Code, res.Body)
		}
		if got, ok := cfg["thread_cpu_platform_supported"]; !ok || got != tc.want {
			t.Fatalf("%s on %s: config = %v, want platform supported = %t", tc.role, runtime.GOOS, cfg, tc.want)
		}
		if history, ok := cfg["history_enabled"]; !ok || history != (logic.IsMonitorHistoryEnabled() && db.DB != nil) {
			t.Fatalf("%s: history setting changed: %v", tc.role, cfg)
		}
	}

	// Never invoke real process discovery on platforms that can sample.
	if runtime.GOOS != "linux" {
		res := post("/monitor/thread/start", admin)
		if res.Code != http.StatusConflict || !strings.Contains(res.Body.String(), "Linux") {
			t.Fatalf("unsupported native start: HTTP %d, %s", res.Code, res.Body)
		}
	}
}
