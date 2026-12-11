package logic

import (
	"bytes"
	"errors"
	"l4d2-manager-next/consts"
	"log"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func useTemporaryBackupDataPath(t *testing.T) {
	t.Helper()
	old := consts.ManagerDataPath
	consts.ManagerDataPath = filepath.Join(t.TempDir(), "data")
	t.Cleanup(func() { consts.ManagerDataPath = old })
}

const legacyWholeBackupFixture = "# 包含旧格式的注释\r\nbackups:\r\n  - name: old-whole\r\n    created_at: 1\r\n    plugins: []\r\n"

func TestBackupStorageStartupAndReadersCopyLegacyYAML(t *testing.T) {
	store, _ := setupPluginTestPaths(t)
	useTemporaryBackupDataPath(t)
	legacy := filepath.Join(store, BackupFileName)
	writeTestFile(t, legacy, legacyWholeBackupFixture)

	done := make(chan error, 1)
	go func() { done <- MigrateWholeBackupStorage() }()
	backups, listErr := ListBackups()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if listErr != nil || len(backups) != 1 || backups[0].Name != "old-whole" {
		t.Fatalf("whole backups: %+v, %v", backups, listErr)
	}
	for _, filename := range []string{legacy, getBackupPath()} {
		if got := string(mustReadPluginFile(t, filename)); got != legacyWholeBackupFixture {
			t.Errorf("%s changed bytes: %q", filename, got)
		}
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(getBackupPath())
		if err != nil || info.Mode().Perm() != backupFileMode {
			t.Errorf("active backup mode: %v, %v", info, err)
		}
	}
}

func TestBackupStorageKeepsExistingDestinationAndLogsConflict(t *testing.T) {
	store, _ := setupPluginTestPaths(t)
	useTemporaryBackupDataPath(t)
	const currentWhole = "backups:\n  - name: new-whole\n    created_at: 1\n    plugins: []\n"
	legacy := filepath.Join(store, BackupFileName)
	active := getBackupPath()
	writeTestFile(t, legacy, legacyWholeBackupFixture)
	writeTestFile(t, active, currentWhole)

	var logs bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(previous) })
	if err := MigrateWholeBackupStorage(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(logs.String(), active) {
		t.Errorf("startup notice lacks authoritative path %s: %s", active, &logs)
	}
	if err := copyWholeBackupIfAbsent([]byte(legacyWholeBackupFixture), backupFileMode); !errors.Is(err, os.ErrExist) {
		t.Errorf("no-replace publish: %v", err)
	}
	if got := string(mustReadPluginFile(t, active)); got != currentWhole {
		t.Errorf("destination changed: %q", got)
	}
	if got := string(mustReadPluginFile(t, legacy)); got != legacyWholeBackupFixture {
		t.Errorf("legacy contents changed: %q", got)
	}
	if files, err := filepath.Glob(filepath.Join(consts.ManagerDataPath, ".manager-backup-*.tmp")); err != nil || len(files) != 0 {
		t.Fatalf("leftover migration files: %v, %v", files, err)
	}
	if whole, err := ListBackups(); err != nil || len(whole) != 1 || whole[0].Name != "new-whole" {
		t.Fatalf("whole backups: %+v, %v", whole, err)
	}
}

func TestBackupStorageDoesNotOverwriteInvalidSourceOrDestination(t *testing.T) {
	store, _ := setupPluginTestPaths(t)
	useTemporaryBackupDataPath(t)
	const invalid = "wrong_field: []\n"
	legacy := filepath.Join(store, BackupFileName)
	active := getBackupPath()
	writeTestFile(t, legacy, invalid)
	if err := MigrateWholeBackupStorage(); err == nil || !strings.Contains(err.Error(), BackupFileName) {
		t.Fatalf("invalid legacy storage: %v", err)
	}
	if _, err := os.Lstat(active); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("invalid legacy was copied: %v", err)
	}
	if got := string(mustReadPluginFile(t, legacy)); got != invalid {
		t.Fatalf("invalid legacy was altered: %q", got)
	}

	writeTestFile(t, legacy, legacyWholeBackupFixture)
	if _, err := ListBackups(); err != nil {
		t.Fatalf("lazy migration after correcting legacy: %v", err)
	}
	if got := string(mustReadPluginFile(t, active)); got != legacyWholeBackupFixture {
		t.Fatalf("retry did not copy the valid legacy bytes: %q", got)
	}

	writeTestFile(t, active, invalid)
	if err := MigrateWholeBackupStorage(); err == nil || !strings.Contains(err.Error(), BackupFileName) {
		t.Fatalf("invalid active storage: %v", err)
	}
	if _, err := ListBackups(); err == nil {
		t.Fatal("invalid destination returned a successful list")
	}
	if got := string(mustReadPluginFile(t, active)); got != invalid {
		t.Fatalf("invalid destination was replaced: %q", got)
	}
	if got := string(mustReadPluginFile(t, legacy)); got != legacyWholeBackupFixture {
		t.Fatalf("valid legacy was altered: %q", got)
	}
}

func TestBackupStorageDeletingLastRecordDoesNotRestoreLegacy(t *testing.T) {
	store, _ := setupPluginTestPaths(t)
	useTemporaryBackupDataPath(t)
	legacy := filepath.Join(store, BackupFileName)
	writeTestFile(t, legacy, legacyWholeBackupFixture)
	if err := DeleteBackup("old-whole"); err != nil {
		t.Fatal(err)
	}
	if err := MigrateWholeBackupStorage(); err != nil {
		t.Fatal(err)
	}
	if whole, err := ListBackups(); err != nil || len(whole) != 0 {
		t.Fatalf("deleted whole backup reappeared: %+v, %v", whole, err)
	}
	if got := string(mustReadPluginFile(t, legacy)); got != legacyWholeBackupFixture {
		t.Fatalf("deleting the last migrated backup changed legacy: %q", got)
	}
}

func TestDecodeBackupConfigAcceptsMergedLegacyRecords(t *testing.T) {
	data := []byte(`defaults: &defaults
  backups:
    - name: merged
      plugins: []
<<: *defaults
`)
	config, err := decodeBackupConfig(data)
	if err != nil || len(config.Backups) != 1 || config.Backups[0].Name != "merged" {
		t.Fatalf("merged backup storage: %+v, %v", config, err)
	}
}
