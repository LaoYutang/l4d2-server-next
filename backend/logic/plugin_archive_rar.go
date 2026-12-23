package logic

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/nwaples/rardecode/v2"
)

func extractPluginRAR(file io.ReaderAt, size int64, dst *pluginArchive) (err error) {
	defer func() {
		switch {
		case errors.Is(err, rardecode.ErrArchiveEncrypted), errors.Is(err, rardecode.ErrArchivedFileEncrypted):
			err = fmt.Errorf("不支持加密的 RAR 插件包: %w", err)
		case errors.Is(err, rardecode.ErrMultiVolume), errors.Is(err, rardecode.ErrBadVolumeNumber):
			err = fmt.Errorf("不支持分卷 RAR 插件包: %w", err)
		case errors.Is(err, rardecode.ErrDictionaryTooLarge):
			err = fmt.Errorf("RAR 解码字典超过 %d MiB: %w", maxPluginDictionary>>20, err)
		case errors.Is(err, io.ErrUnexpectedEOF), errors.Is(err, rardecode.ErrBadBlockHeader):
			err = fmt.Errorf("RAR 插件包损坏或不完整: %w", err)
		}
	}()

	var marker [8]byte
	if _, err := file.ReadAt(marker[:], 0); err != nil {
		return io.ErrUnexpectedEOF
	}
	rar5 := marker[6] == 1
	if err := checkPluginRARBlocks(file, size, rar5); err != nil {
		return err
	}
	// NewReader 只访问传入的数据，不会按名称在磁盘上查找其他分卷。
	r, err := rardecode.NewReader(io.NewSectionReader(file, 0, size), rardecode.MaxDictionarySize(maxPluginDictionary))
	if err != nil {
		return err
	}
	for {
		h, err := r.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if h.Encrypted || h.HeaderEncrypted {
			return rardecode.ErrArchivedFileEncrypted
		}
		if !ordinaryRARMember(h) {
			return errors.New("RAR 插件包不允许链接或特殊文件")
		}
		if h.UnKnownSize || h.UnPackedSize < 0 || h.PackedSize < 0 || h.PackedSize > size {
			return errors.New("RAR 条目大小无效")
		}
		var src io.Reader = r
		if h.IsDir {
			if h.PackedSize != 0 || h.UnPackedSize != 0 {
				return errors.New("RAR 目录包含文件数据")
			}
			src = nil
		}
		name := h.Name
		if !rar5 && !utf8.ValidString(name) {
			// rardecode 先将 RAR4 中所有 0x5C 换成 '/'，包括 GBK 双字节
			// 字符的尾字节。先还原，交给 add 解码后再规范化路径分隔符。
			name = strings.ReplaceAll(name, "/", "\\")
		}
		// 包括被过滤的文件也必须读到 EOF，以校验 CRC 并维持固实压缩字典。
		if err := dst.add(name, h.Mode(), h.UnPackedSize, src); err != nil {
			return err
		}
	}
}

func ordinaryRARMember(h *rardecode.FileHeader) bool {
	if h.LinkType != rardecode.LinkTypeNone || h.LinkTarget != "" || h.LinkTargetIsDir {
		return false
	}
	// FileHeader.Mode 未映射 Unix 设备、管道、套接字及 Windows 重解析点。
	switch h.HostOS {
	case rardecode.HostOSUnix:
		kind := h.Attributes & 0170000
		return kind == 0 || kind == 0100000 && !h.IsDir || kind == 0040000 && h.IsDir
	case rardecode.HostOSMSDOS, rardecode.HostOSOS2, rardecode.HostOSWindows:
		const volumeLabel, device, reparsePoint = 0x8, 0x40, 0x400
		return h.Attributes&(volumeLabel|device|reparsePoint) == 0 && (h.IsDir || h.Attributes&0x10 == 0)
	default:
		return false
	}
}

// rardecode 不公开主头和文件头的分卷位，最后一卷及截断在块边界的 RAR4
// 都可能以正常 EOF 结束。只读块前缀，检查分卷标记、块边界和结束块。
func checkPluginRARBlocks(file io.ReaderAt, size int64, rar5 bool) error {
	var prefix [64]byte
	offset := int64(7)
	if rar5 {
		offset++
	}
	for blocks := 0; offset < size; blocks++ {
		// 为文件之外的服务块留出余量，同时限制无文件的空块流。
		if blocks >= 2*maxPluginEntries+2 {
			return errors.New("RAR 块数量超过限制")
		}
		b := prefix[:min(int64(len(prefix)), size-offset)]
		if _, err := file.ReadAt(b, offset); err != nil || len(b) < 7 {
			return io.ErrUnexpectedEOF
		}
		var header, packed uint64
		var end bool
		if rar5 {
			r := bytes.NewReader(b[4:]) // 跳过 CRC32
			var err error
			read := func() uint64 {
				if err != nil {
					return 0
				}
				var value uint64
				value, err = binary.ReadUvarint(r)
				return value
			}
			header = read()
			if header > 2<<20 { // RAR5 头的格式上限
				return rardecode.ErrBadBlockHeader
			}
			header += uint64(len(b) - r.Len())
			kind, flags := read(), read()
			if flags&1 != 0 {
				read() // 附加区域长度
			}
			if flags&2 != 0 {
				packed = read()
			}
			end = kind == 5
			var volumeFlags uint64
			if kind == 1 || end {
				volumeFlags = read()
			}
			if flags&0x18 != 0 || kind == 1 && volumeFlags&3 != 0 || end && volumeFlags&1 != 0 {
				return rardecode.ErrMultiVolume
			}
			if kind == 4 {
				return rardecode.ErrArchiveEncrypted
			}
			if err != nil {
				return rardecode.ErrBadBlockHeader
			}
		} else {
			kind, flags := b[2], binary.LittleEndian.Uint16(b[3:])
			header = uint64(binary.LittleEndian.Uint16(b[5:]))
			if flags&0x8000 != 0 {
				if len(b) < 11 || header < 11 {
					return rardecode.ErrBadBlockHeader
				}
				packed = uint64(binary.LittleEndian.Uint32(b[7:]))
			}
			end = kind == 0x7b
			member := kind == 0x74 || kind == 0x7a
			if kind == 0x73 && flags&0x101 != 0 || member && flags&3 != 0 || end && flags&1 != 0 {
				return rardecode.ErrMultiVolume
			}
			if kind == 0x73 && flags&0x80 != 0 || member && flags&4 != 0 {
				return rardecode.ErrArchiveEncrypted
			}
			if member && flags&0x100 != 0 {
				if header < 40 || len(b) < 40 {
					return rardecode.ErrBadBlockHeader
				}
				packed |= uint64(binary.LittleEndian.Uint32(b[32:])) << 32
			}
		}
		left := uint64(size - offset)
		if header < 7 || header > left || packed > left-header {
			return rardecode.ErrBadBlockHeader
		}
		offset += int64(header + packed)
		if end {
			return nil
		}
	}
	return io.ErrUnexpectedEOF
}
