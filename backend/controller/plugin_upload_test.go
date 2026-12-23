package controller

import (
	"bytes"
	"l4d2-manager-next/logic"
	"l4d2-manager-next/model"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestPluginUploadMultipart(t *testing.T) {
	store := t.TempDir()
	t.Setenv(logic.PluginStorePathEnv, store)
	old := enqueueAuditLog
	var records []model.AuditLog
	enqueueAuditLog = func(entry model.AuditLog) { records = append(records, entry) }
	t.Cleanup(func() { enqueueAuditLog = old })
	router := gin.New()
	router.MaxMultipartMemory = 1 // exercise disk-backed files, including shared sections
	role := "guest"
	router.POST("/plugins/upload", func(c *gin.Context) { c.Set("role", role) }, UploadPlugin)
	post := func(length int64, names ...string) *httptest.ResponseRecorder {
		t.Helper()
		var b bytes.Buffer
		form := multipart.NewWriter(&b)
		for _, name := range names {
			part, err := form.CreateFormFile("file", name)
			if err != nil {
				t.Fatal(err)
			}
			fixture := "rar5-single.rar"
			if name == "Two.7Z" {
				fixture = "sample.7z"
			}
			data, err := os.ReadFile(filepath.Join("../logic/testdata/plugin_archive", fixture))
			if err != nil {
				t.Fatal(err)
			}
			if _, err = part.Write(data); err != nil {
				t.Fatal(err)
			}
		}
		if err := form.Close(); err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodPost, "/plugins/upload", &b)
		req.Header.Set("Content-Type", form.FormDataContentType())
		if length != 0 {
			req.ContentLength = length
		}
		w := httptest.NewRecorder()
		router.ServeHTTP(w, req)
		return w
	}
	if w := post(0, "One.zip"); w.Code != http.StatusForbidden {
		t.Fatal(w.Code)
	}
	role = "admin"
	if w := post(logic.MaxPluginUploadBytes+(2<<20), "One.zip"); w.Code != http.StatusRequestEntityTooLarge {
		t.Fatal(w.Code)
	}
	if w := post(0, "One.zip"); w.Code != http.StatusOK {
		t.Fatal(w.Code, w.Body)
	}
	if w := post(-1, "One.zip", "Two.7Z"); w.Code < 400 || !bytes.Contains(w.Body.Bytes(), []byte("已存在")) {
		t.Fatal(w.Code, w.Body)
	}
	for _, name := range []string{"One", "Two"} {
		if _, err := os.Stat(filepath.Join(store, name, "LICENSE")); err != nil {
			t.Error(err)
		}
	}
	if len(records) != 2 || !records[0].Success || records[1].Success {
		t.Fatalf("unexpected audit results: %+v", records)
	}
}
