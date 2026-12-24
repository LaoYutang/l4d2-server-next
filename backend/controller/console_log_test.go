package controller

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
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
	oldGamePath := consts.GamePath
	consts.GamePath = t.TempDir()
	t.Cleanup(func() { consts.GamePath = oldGamePath })
	t.Setenv("L4D2_RCON_URL", "")
	t.Setenv("L4D2_RCON_PASSWORD", "")
	path := filepath.Join(consts.GamePath, "console.log")
	oldAudit := enqueueAuditLog
	var audit model.AuditLog
	enqueueAuditLog = func(item model.AuditLog) { audit = item }
	t.Cleanup(func() { enqueueAuditLog = oldAudit })
	call := func(handler gin.HandlerFunc, role, method, url, body string, want int) string {
		t.Helper()
		r := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(r)
		c.Set("role", role)
		// A regression that opens a stream on a rejected request must not hang.
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
		defer cancel()
		c.Request = httptest.NewRequestWithContext(ctx, method, url, strings.NewReader(body))
		handler(c)
		if r.Code != want {
			t.Fatalf("%s returned %d: %s", url, r.Code, r.Body.String())
		}
		return r.Body.String()
	}
	list := func(role string) LogListResponse {
		t.Helper()
		var data LogListResponse
		if err := json.Unmarshal([]byte(call(ListSourceModLogs, role, "POST", "/logs/list", "", 200)), &data); err != nil {
			t.Fatal(err)
		}
		return data
	}
	const stream = "/logs/stream?source=console"
	const clearPath = "/logs/console/clear"
	if list("admin").Console != nil {
		t.Fatal("missing log was listed")
	}
	call(StreamSourceModLog, "admin", "GET", stream, "", 404)
	call(ClearConsoleLog, "admin", "POST", clearPath, "", 404)
	if audit.Success || audit.Path != clearPath {
		t.Fatalf("missing log cleanup audit: %+v", audit)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("missing log was created: %v", err)
	}

	// A stopped server's log is readable without SourceMod, RCON or a writer.
	if err := os.WriteFile(path, []byte("old\n"), 0600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-90 * 24 * time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	if got := list("admin"); got.Installed || got.Console == nil || got.Console.Name != "console.log" || got.Console.Size != 4 {
		t.Fatalf("old log visibility: %+v", got)
	}
	call(StreamSourceModLog, "admin", "GET", stream+"&file=server.cfg", "", 400)
	call(ClearConsoleLog, "admin", "POST", clearPath+"?file=other.log", "", 400)
	call(ClearConsoleLog, "admin", "POST", clearPath, "{}", 400)
	for _, role := range []string{"guest", "map_uploader"} {
		if list(role).Console != nil {
			t.Fatalf("console log visible to %s", role)
		}
		call(StreamSourceModLog, role, "GET", stream, "", 403)
		call(ClearConsoleLog, role, "POST", clearPath, "", 403)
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
	expect := func(s *bufio.Scanner, want string) {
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
	s := bufio.NewScanner(resp.Body)
	expect(s, `data: {"line":"old"}`)
	writer, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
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
	write("新增")
	expect(s, `data: {"line":"新增"}`)
	call(ClearConsoleLog, "admin", "POST", clearPath, "", 200)
	if !audit.Success || audit.Path != clearPath {
		t.Fatalf("audit: %+v", audit)
	}
	if got := list("admin"); got.Installed || got.Console == nil || got.Console.Size != 0 {
		t.Fatalf("empty log hidden: %+v", got)
	}
	empty, err := client.Get(server.URL + stream)
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Body.Close()
	if empty.StatusCode != 200 || empty.Header.Get("Content-Type") != "text/event-stream" {
		t.Fatalf("empty stream: %s, %v", empty.Status, empty.Header)
	}
	write("new output longer than original")
	expect(s, "event:reset")
	expect(s, `data: {"line":"new output longer than original"}`)
	expect(bufio.NewScanner(empty.Body), `data: {"line":"new output longer than original"}`)
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != "new output longer than original\n" {
		t.Fatalf("unexpected log %q: %v", b, err)
	}

	// Release the append handle before renaming on Windows. The stream must
	// stop following the old file when it disappears from the configured path.
	if err := os.Rename(path, filepath.Join(consts.GamePath, "old.log")); err != nil {
		t.Fatal(err)
	}
	expect(s, "event:unavailable")
	if list("admin").Console != nil {
		t.Fatal("renamed log still visible")
	}

	// An unrelated SourceMod file with the same name must never be cleared.
	other := filepath.Join(consts.GamePath, "addons", "sourcemod", "logs", "console.log")
	if err := os.MkdirAll(filepath.Dir(other), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(other, []byte("separate"), 0600); err != nil {
		t.Fatal(err)
	}
	call(ClearConsoleLog, "admin", "POST", clearPath, "", 404)
	if err := os.WriteFile(path, []byte("game"), 0600); err != nil {
		t.Fatal(err)
	}
	call(ClearConsoleLog, "admin", "POST", clearPath, "", 200)
	for p, want := range map[string]string{other: "separate", path: ""} {
		if b, err := os.ReadFile(p); err != nil || string(b) != want {
			t.Fatalf("unexpected log %q: %v", b, err)
		}
	}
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
