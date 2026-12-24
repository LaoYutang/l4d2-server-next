package controller

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"net"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"l4d2-manager-next/consts"
	"l4d2-manager-next/model"

	"github.com/gin-gonic/gin"
)

func TestConsoleLogEndpoints(t *testing.T) {
	logs := setupSourceModLogControllerTestDir(t)
	path := filepath.Join(consts.GamePath, "console.log")
	writer, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	write := func(s string) {
		t.Helper()
		if _, err := writer.WriteString(s + "\n"); err != nil {
			t.Fatal(err)
		}
	}
	write("old")
	oldAudit := enqueueAuditLog
	var audit model.AuditLog
	enqueueAuditLog = func(item model.AuditLog) { audit = item }
	t.Cleanup(func() { enqueueAuditLog = oldAudit })
	call := func(handler gin.HandlerFunc, role, method, url, body string, want int) string {
		t.Helper()
		r := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(r)
		c.Set("role", role)
		c.Request = httptest.NewRequest(method, url, strings.NewReader(body))
		handler(c)
		if r.Code != want {
			t.Fatalf("%s returned %d: %s", url, r.Code, r.Body.String())
		}
		return r.Body.String()
	}
	list := func(role string) *consoleLogInfo {
		t.Helper()
		var data LogListResponse
		if err := json.Unmarshal([]byte(call(ListSourceModLogs, role, "POST", "/logs/list", "", 200)), &data); err != nil {
			t.Fatal(err)
		}
		return data.Console
	}
	const stream = "/logs/stream?source=console"
	const clearPath = "/logs/console/clear"
	t.Setenv("L4D2_RCON_URL", "")
	if list("admin") != nil {
		t.Fatal("residual file was listed")
	}
	call(StreamSourceModLog, "admin", "GET", stream, "", 404)
	call(ClearConsoleLog, "admin", "POST", clearPath, "", 404)
	if audit.Success {
		t.Fatal("unavailable cleanup audited as successful")
	}
	call(StreamSourceModLog, "admin", "GET", stream+"&file=server.cfg", "", 400)
	call(ClearConsoleLog, "admin", "POST", clearPath+"?file=other.log", "", 400)
	call(ClearConsoleLog, "admin", "POST", clearPath, "{}", 400)
	for _, role := range []string{"guest", "map_uploader"} {
		call(StreamSourceModLog, role, "GET", stream, "", 403)
		call(ClearConsoleLog, role, "POST", clearPath, "", 403)
	}
	// A local test RCON server stands in for the optional SourceMod plugin.
	marker := filepath.Join(consts.GamePath, "addons", "sourcemod", "data", "l4d2_manager_condebug.txt")
	if err := os.MkdirAll(filepath.Dir(marker), 0700); err != nil {
		t.Fatal(err)
	}
	const id = "1234567890ABCDEF"
	setMarker := func(value string) {
		t.Helper()
		if err := os.WriteFile(marker, []byte(value+"\r\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("L4D2_RCON_URL", listener.Addr().String())
	t.Setenv("L4D2_RCON_PASSWORD", "test-password")
	done := make(chan error, 1)
	go func() {
		for {
			if err := serveTestRCONCommand(listener, "l4d2_manager_condebug", "condebug "+id+"\n"); err != nil {
				done <- err
				return
			}
		}
	}()
	defer func() {
		listener.Close()
		if err := <-done; !errors.Is(err, net.ErrClosed) {
			t.Errorf("RCON: %v", err)
		}
	}()
	setMarker("BADBADBADBADBAD0")
	if list("admin") != nil {
		t.Fatal("wrong instance was listed")
	}
	call(ClearConsoleLog, "admin", "POST", clearPath, "", 404)
	setMarker(id)
	if got := list("admin"); got == nil || got.Name != "console.log" || got.Size != 4 || list("guest") != nil {
		t.Fatalf("visibility: %+v", got)
	}
	// An unrelated SourceMod file with the same name must never be cleared.
	other := filepath.Join(logs, "console.log")
	if err := os.WriteFile(other, []byte("separate"), 0600); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	router.GET("/logs/stream", func(c *gin.Context) { c.Set("role", "admin"); StreamSourceModLog(c) })
	server := httptest.NewServer(router)
	defer server.Close()
	client := server.Client()
	client.Timeout = 9 * time.Second
	resp, err := client.Get(server.URL + stream)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	s := bufio.NewScanner(resp.Body)
	expect := func(want string) {
		t.Helper()
		for s.Scan() {
			if s.Text() == "" || s.Text() == "data:{}" {
				continue
			}
			if s.Text() != want {
				t.Fatalf("SSE %q, expected %q", s.Text(), want)
			}
			return
		}
		t.Fatalf("missing SSE %q: %v", want, s.Err())
	}
	expect(`data: {"line":"old"}`)
	write("新增")
	expect(`data: {"line":"新增"}`)
	call(ClearConsoleLog, "admin", "POST", clearPath, "", 200)
	if !audit.Success || audit.Path != clearPath {
		t.Fatalf("audit: %+v", audit)
	}
	if got := list("admin"); got == nil || got.Size != 0 {
		t.Fatalf("empty log hidden: %+v", got)
	}
	write("new output longer than original")
	expect("event:reset")
	expect(`data: {"line":"new output longer than original"}`)
	for p, want := range map[string]string{other: "separate", path: "new output longer than original\n"} {
		if b, err := os.ReadFile(p); err != nil || string(b) != want {
			t.Fatalf("unexpected log %q: %v", b, err)
		}
	}
	setMarker("stale")
	expect("event:unavailable")
}

func TestRecentLogLinesBoundedSnapshot(t *testing.T) {
	f, err := os.CreateTemp(t.TempDir(), "history")
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	data := strings.Repeat("x", 220*1024) + "\n" + strings.Repeat("old\r\n", 210) + "last\n"
	if _, err := f.WriteString(data + "new\n"); err != nil {
		t.Fatal(err)
	}
	lines, err := recentLogLines(f, int64(len(data)))
	if err != nil || len(lines) != 200 || !bytes.Equal(lines[199], []byte("last")) {
		t.Fatalf("history count=%d: %v", len(lines), err)
	}
	if lines, err := recentLogLines(f, 215*1024); err != nil || len(lines) != 0 {
		t.Fatalf("retrieved partial oversized line: %d, %v", len(lines), err)
	}
}
