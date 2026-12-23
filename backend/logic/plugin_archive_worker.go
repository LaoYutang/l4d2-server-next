package logic

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
)

const (
	pluginDecoderArg    = "--decode-plugin-archive"
	pluginDecoderMemory = 512 << 20
)

// Some decoders allocate from archive metadata before the first file is
// returned. Run the same executable in a private working directory, with no
// server startup, credentials or external extractor. This also confines codec
// registration, fatal allocation errors and panics to the worker.
func init() {
	if len(os.Args) != 2 || os.Args[1] != pluginDecoderArg {
		return
	}
	if err := runPluginDecoder(); err != nil {
		fmt.Fprint(os.Stdout, err)
		os.Exit(1)
	}
	os.Exit(0)
}

func runPluginDecoder() error {
	if err := limitPluginDecoderMemory(); err != nil {
		return fmt.Errorf("无法限制插件解码内存: %w", err)
	}
	info, err := os.Stdin.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxPluginUploadBytes {
		return errors.New("无效的插件压缩包")
	}
	root, err := os.OpenRoot("payload")
	if err != nil {
		return err
	}
	defer root.Close()
	dst := &pluginArchive{root: root}
	var buf [8]byte
	n, _ := os.Stdin.ReadAt(buf[:], 0)
	sig := buf[:n]
	switch {
	case bytes.HasPrefix(sig, []byte("PK\x03\x04")), bytes.HasPrefix(sig, []byte("PK\x05\x06")):
		return extractPluginZIP(os.Stdin, info.Size(), dst)
	case bytes.HasPrefix(sig, []byte("7z\xbc\xaf\x27\x1c")):
		return extractPlugin7z(os.Stdin, info.Size(), dst)
	case bytes.HasPrefix(sig, []byte("Rar!\x1a\x07\x00")), bytes.Equal(sig, []byte("Rar!\x1a\x07\x01\x00")):
		return extractPluginRAR(os.Stdin, info.Size(), dst)
	case bytes.HasPrefix(sig, []byte("PK\x07\x08")):
		return errors.New("不支持分卷 ZIP 插件包")
	default:
		return errors.New("无法识别插件压缩包，请上传完整的 ZIP、7z 或 RAR 文件")
	}
}

func decodePluginArchive(ctx context.Context, root *os.Root, stage string, file io.ReaderAt, size int64) error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	if err := root.Mkdir(filepath.Join(stage, "payload"), 0755); err != nil {
		return err
	}
	// Multipart may use a section of a shared file. Pass only this archive to
	// the child, reusing an exact standalone file when possible.
	input, ok := file.(*os.File)
	if ok {
		info, err := input.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() != size {
			return errors.New("插件压缩包大小不匹配")
		}
	} else {
		input, err = root.OpenFile(filepath.Join(stage, "archive"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return err
		}
		defer input.Close()
		if _, err = io.CopyN(input, io.NewSectionReader(file, 0, size), size); err != nil {
			return err
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, pluginDecoderArg)
	cmd.Dir = filepath.Join(root.Name(), stage)
	cmd.Env = []string{"GOMEMLIMIT=320MiB", "GOMAXPROCS=2"}
	cmd.Stdin = input
	configurePluginDecoder(cmd)
	message, err := cmd.Output()
	if ctx.Err() != nil {
		return fmt.Errorf("插件解压已取消或超时: %w", ctx.Err())
	}
	if err != nil {
		if len(message) > 0 {
			return fmt.Errorf("插件解压失败: %s", message)
		}
		return fmt.Errorf("插件解码进程异常，压缩包可能损坏或超出内存限制: %w", err)
	}
	return nil
}
