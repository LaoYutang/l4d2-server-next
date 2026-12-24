package logic

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestConsoleFileTruncateKeepsAppendWriter(t *testing.T) {
	game := t.TempDir()
	path := filepath.Join(game, "console.log")
	writer, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Close()
	if _, err := writer.WriteString("old output\n"); err != nil {
		t.Fatal(err)
	}
	reader, err := openConsoleFile(game, false)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	file, err := openConsoleFile(game, true)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if got, err := io.ReadAll(reader); err != nil || string(got) != "old output\n" {
		t.Fatalf("opening for cleanup changed content: %q, %v", got, err)
	}
	if err := file.Truncate(0); err != nil {
		t.Fatal(err)
	}
	if !sameConsoleFile(game, writer) || !sameConsoleFile(game, reader) {
		t.Fatal("truncate replaced the file")
	}
	if _, err := writer.WriteString("new\n"); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(path); err != nil || string(got) != "new\n" {
		t.Fatalf("original writer failed to append at new end: %q, %v", got, err)
	}
}

func TestConsoleFileRejectsUnsafeEntries(t *testing.T) {
	checkRejected := func(t *testing.T, game string) {
		t.Helper()
		for _, writable := range []bool{false, true} {
			if file, err := openConsoleFile(game, writable); err == nil {
				file.Close()
				t.Fatalf("accepted unsafe file (writable=%v)", writable)
			}
		}
	}
	t.Run("missing", func(t *testing.T) {
		game := t.TempDir()
		checkRejected(t, game)
		if _, err := os.Lstat(filepath.Join(game, "console.log")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("missing file recreated: %v", err)
		}
	})
	t.Run("directory", func(t *testing.T) {
		game := t.TempDir()
		if err := os.Mkdir(filepath.Join(game, "console.log"), 0700); err != nil {
			t.Fatal(err)
		}
		checkRejected(t, game)
	})
	t.Run("symlink within game", func(t *testing.T) {
		game := t.TempDir()
		target := filepath.Join(game, "other.log")
		if err := os.WriteFile(target, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink("other.log", filepath.Join(game, "console.log")); err != nil {
			t.Skipf("symlinks unavailable: %v", err)
		}
		checkRejected(t, game)
		if got, err := os.ReadFile(target); err != nil || string(got) != "keep" {
			t.Fatalf("symlink target changed: %q, %v", got, err)
		}
	})
	t.Run("hard link added while streaming", func(t *testing.T) {
		game := t.TempDir()
		path := filepath.Join(game, "console.log")
		if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
			t.Fatal(err)
		}
		reader, err := openConsoleFile(game, false)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		if err := os.Link(path, filepath.Join(game, "other.log")); err != nil {
			t.Skipf("hard links unavailable: %v", err)
		}
		if sameConsoleFile(game, reader) {
			t.Fatal("stream accepted a newly hard-linked file")
		}
		checkRejected(t, game)
	})
}

func TestConsoleFileDetectsReplacement(t *testing.T) {
	game := t.TempDir()
	path := filepath.Join(game, "console.log")
	if err := os.WriteFile(path, []byte("old"), 0600); err != nil {
		t.Fatal(err)
	}
	reader, err := openConsoleFile(game, false)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	before, err := reader.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, filepath.Join(game, "old.log")); err != nil {
		t.Fatal(err)
	}
	if sameConsoleFile(game, reader) {
		t.Fatal("stream accepted a missing file")
	}
	if err := os.WriteFile(path, []byte("new"), 0600); err != nil {
		t.Fatal(err)
	}
	if sameConsoleFile(game, reader) {
		t.Fatal("stream accepted a different file")
	}
	root, err := os.OpenRoot(game)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	replacement, err := openConsoleEntry(root, os.O_WRONLY)
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	if matchesConsoleEntry(root, replacement, before) {
		t.Fatal("accepted a different file between Lstat and open")
	}
}
