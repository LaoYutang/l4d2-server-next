package logic

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"

	"github.com/bodgit/sevenzip"
	"github.com/klauspost/compress/zstd"
	"github.com/stangelandcl/ppmd"
	"github.com/ulikunitz/xz/lzma"
)

// 7z 分卷是原包的连续片段。只接受在当前文件内完整结束的 Next Header，
// 使用 NewReader，避免按文件名自动查找和打开相邻卷。
func extractPlugin7z(file io.ReaderAt, size int64, dst *pluginArchive) error {
	var start [32]byte
	if _, err := file.ReadAt(start[:], 0); err != nil {
		return errors.New("7z 文件头不完整")
	}
	offset := binary.LittleEndian.Uint64(start[12:])
	length := binary.LittleEndian.Uint64(start[20:])
	if size < 32 || offset > uint64(size-32) || length == 0 || length != uint64(size-32)-offset {
		return errors.New("7z 文件不完整或为分卷包，请上传完整的单个压缩包")
	}

	// 注册表是进程级的。此函数只在一次性的插件解压子进程中执行，
	// 在 NewReader 解码压缩文件头之前生效，不影响地图上传。
	registerPlugin7zDecoders()
	reader, err := sevenzip.NewReader(file, size)
	if err != nil {
		return fmt.Errorf("解析 7z 文件头失败：%w", err)
	}
	if len(reader.File) > maxPluginEntries {
		return errors.New("7z 文件数量超过限制")
	}
	for _, f := range reader.File {
		// Mode() 不会报告 Windows 的重解析点、设备、卷标及未知 POSIX 类型。
		kind := f.Attributes >> 28
		if f.Attributes&(0x400|0x40|0x08) != 0 || (kind != 0 && kind != 4 && kind != 8) {
			return errors.New("7z 插件包不支持链接或特殊文件")
		}
		mode := f.Mode()
		if f.UncompressedSize > maxPluginExpanded || (mode.IsDir() && f.UncompressedSize != 0) {
			return errors.New("7z 条目大小异常或超过限制")
		}
		src, err := f.Open()
		if err != nil {
			return fmt.Errorf("打开 7z 条目失败：%w", err)
		}
		// sevenzip 不自动校验文件数据的 CRC，且 0 也用于表示没有校验值。
		checksum := crc32.NewIEEE()
		var content io.Reader
		if !mode.IsDir() {
			content = io.TeeReader(src, checksum)
		}
		addErr := dst.add(f.Name, mode, int64(f.UncompressedSize), content)
		if err := errors.Join(addErr, src.Close()); err != nil {
			return err
		}
		if f.CRC32 != 0 && f.CRC32 != checksum.Sum32() {
			return fmt.Errorf("7z 文件校验失败：%s", f.Name)
		}
	}
	return nil
}

const (
	plugin7zAES   = "\x06\xf1\x07\x01"
	plugin7zLZMA  = "\x03\x01\x01"
	plugin7zLZMA2 = "\x21"
	plugin7zPPMd  = "\x03\x04\x01"
	plugin7zZstd  = "\x04\xf7\x11\x01"
)

// ReadError.Encrypted 只在部分解码错误中出现。直接在 AES 解码器入口
// 拒绝加密头及加密数据，包括空密码，避免先执行密码派生。
func registerPlugin7zDecoders() {
	sevenzip.RegisterDecompressor([]byte(plugin7zAES), func([]byte, uint64, []io.ReadCloser) (io.ReadCloser, error) {
		return nil, errors.New("不支持加密的 7z 插件包")
	})
	for _, method := range []string{plugin7zLZMA, plugin7zLZMA2, plugin7zPPMd, plugin7zZstd} {
		sevenzip.RegisterDecompressor([]byte(method), func(props []byte, size uint64, inputs []io.ReadCloser) (io.ReadCloser, error) {
			if len(inputs) != 1 || size > maxPluginExpanded {
				return nil, errors.New("7z 数据流异常或解压大小超过限制")
			}
			decoded, err := decodePlugin7zStream(method, props, size, inputs[0])
			if err != nil {
				return nil, err
			}
			return plugin7zStream{decoded, inputs[0]}, nil
		})
	}
}

type plugin7zStream struct {
	io.Reader
	src io.Closer
}

func (s plugin7zStream) Close() error {
	if c, ok := s.Reader.(io.Closer); ok {
		return errors.Join(c.Close(), s.src.Close())
	}
	return s.src.Close()
}

func decodePlugin7zStream(method string, props []byte, size uint64, src io.Reader) (io.Reader, error) {
	invalid := errors.New("7z 解码参数异常或字典内存超过限制")
	switch method {
	case plugin7zLZMA, plugin7zPPMd:
		if len(props) != 5 {
			return nil, invalid
		}
		dict := binary.LittleEndian.Uint32(props[1:])
		if dict > maxPluginDictionary {
			return nil, invalid
		}
		if method == plugin7zPPMd {
			r, err := ppmd.NewH7zReader(src, int(props[0]), int(dict), int(size))
			return &r, err
		}
		// 7z 将 LZMA 属性与解压大小分开保存，恢复标准 LZMA 流头。
		var header [lzma.HeaderLen]byte
		copy(header[:], props)
		binary.LittleEndian.PutUint64(header[5:], size)
		cfg := lzma.ReaderConfig{DictCap: maxPluginDictionary}
		return cfg.NewReader(bufio.NewReader(io.MultiReader(bytes.NewReader(header[:]), src)))
	case plugin7zLZMA2:
		if len(props) != 1 || props[0] > 40 {
			return nil, invalid
		}
		dict := uint64(2|props[0]&1) << (props[0]/2 + 11)
		if dict > maxPluginDictionary {
			return nil, invalid
		}
		cfg := lzma.Reader2Config{DictCap: int(dict)}
		return cfg.NewReader2(src)
	case plugin7zZstd:
		r, err := zstd.NewReader(src, zstd.WithDecoderMaxMemory(maxPluginDictionary), zstd.WithDecoderConcurrency(1))
		if err != nil {
			return nil, err
		}
		return r.IOReadCloser(), nil
	default:
		return nil, invalid
	}
}
