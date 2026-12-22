package logic

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

const (
	maxStoreFiles    = 20000
	maxStoreExpanded = 1 << 30
)

type storeArchiveReader struct {
	ctx context.Context
	io.Reader
}

func (r storeArchiveReader) Read(buf []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.Reader.Read(buf)
}

// One release asset installs exactly one plugin. Its filename is unrelated to the plugin name.
func extractStorePackage(ctx context.Context, file io.ReaderAt, size int64, dest *os.Root) error {
	z, err := zip.NewReader(file, size)
	if err != nil {
		return fmt.Errorf("无效的插件 ZIP: %w", err)
	}
	if len(z.File) > maxStoreFiles {
		return errors.New("插件 ZIP 文件数超限")
	}
	seen := map[string]bool{}
	var expanded uint64
	hasGameFile := false
	for _, entry := range z.File {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := strings.ReplaceAll(decodeZipName(entry.Name), "\\", "/")
		if isJunkFile(name) {
			continue
		}
		rel, err := cleanPluginPath(strings.TrimSuffix(name, "/"))
		if err != nil {
			return err
		}
		key := strings.ToLower(rel)
		if seen[key] {
			return fmt.Errorf("插件 ZIP 路径重复: %s", rel)
		}
		seen[key] = true
		mode := entry.Mode()
		if mode.Type() != 0 && mode.Type() != os.ModeDir {
			return fmt.Errorf("插件 ZIP 含链接或特殊文件: %s", rel)
		}
		inGame := strings.HasPrefix(rel, "left4dead2/")
		if mode.IsDir() {
			if !inGame && rel != "left4dead2" {
				return fmt.Errorf("无效的插件目录: %s", rel)
			}
			continue
		}
		if !inGame && !isPluginRootDocument(rel, mode) {
			return fmt.Errorf("无效的插件路径: %s", rel)
		}
		if entry.UncompressedSize64 > maxStoreExpanded-expanded {
			return errors.New("插件 ZIP 解压大小超限")
		}
		expanded += entry.UncompressedSize64
		if err := dest.MkdirAll(path.Dir(rel), 0755); err != nil {
			return err
		}
		if err := extractStoreFile(ctx, dest, rel, entry); err != nil {
			return fmt.Errorf("解压 %s 失败: %w", rel, err)
		}
		hasGameFile = hasGameFile || inGame
	}
	if !hasGameFile {
		return errors.New("插件 ZIP 缺少 left4dead2 文件")
	}
	return nil
}

func extractStoreFile(ctx context.Context, dest *os.Root, name string, entry *zip.File) error {
	r, err := entry.Open()
	if err != nil {
		return err
	}
	defer r.Close()
	out, err := dest.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644|entry.Mode().Perm()&0111)
	if err != nil {
		return err
	}
	size := int64(entry.UncompressedSize64)
	n, err := io.Copy(out, io.LimitReader(storeArchiveReader{ctx, r}, size+1))
	if err = errors.Join(err, out.Close()); err != nil {
		return err
	}
	if n != size {
		return errors.New("解压大小不匹配")
	}
	return nil
}
