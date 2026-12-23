package logic

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
)

var errPluginSplitZIP = errors.New("不支持分卷 ZIP 插件包")

func extractPluginZIP(file io.ReaderAt, size int64, dst *pluginArchive) error {
	offset, err := pluginZIPDirectory(file, size)
	if err != nil {
		return err
	}
	z, err := zip.NewReader(file, size)
	if err != nil {
		return fmt.Errorf("无效的插件 ZIP: %w", err)
	}
	if len(z.File) > maxPluginEntries {
		return errors.New("ZIP 条目超过 20000 个")
	}
	for _, f := range z.File {
		// archive/zip doesn't expose each entry's disk number, or check
		// encryption flags and link metadata in both copies of the header.
		var h [46]byte
		if _, err := file.ReadAt(h[:], offset); err != nil || string(h[:4]) != "PK\x01\x02" {
			return zip.ErrFormat
		}
		local, err := pluginZIPLocalOffset(h[:], f.Extra)
		if err != nil {
			return err
		}
		offset += int64(len(h) + len(f.Name) + len(f.Extra) + len(f.Comment))
		if err := checkPluginZIPHeader(file, local, f); err != nil {
			return err
		}
		if f.UncompressedSize64 > maxPluginExpanded {
			return errors.New("插件解压大小超过 1 GiB")
		}
		src, err := f.Open()
		if err != nil {
			return err
		}
		err = dst.add(f.Name, f.Mode(), int64(f.UncompressedSize64), src)
		if err = errors.Join(err, src.Close()); err != nil {
			return err
		}
	}
	return nil
}

// Some writers force ZIP64 even for small packages. Only sentinel fields
// have a corresponding value in the ZIP64 extra, in the order specified.
func pluginZIPLocalOffset(h, extra []byte) (int64, error) {
	le := binary.LittleEndian
	disk, off := le.Uint16(h[34:]), le.Uint32(h[42:])
	if disk != 0 && disk != 0xffff {
		return 0, errPluginSplitZIP
	}
	if off != 0xffffffff && disk == 0 {
		return int64(off), nil
	}
	for len(extra) >= 4 {
		id, n := le.Uint16(extra), int(le.Uint16(extra[2:]))
		if n > len(extra)-4 {
			break
		}
		x := extra[4 : 4+n]
		extra = extra[4+n:]
		if id != 1 {
			continue
		}
		var offset uint64
		for _, pos := range []int{24, 20, 42} {
			offset = uint64(le.Uint32(h[pos:]))
			if offset == 0xffffffff {
				if len(x) < 8 {
					return 0, zip.ErrFormat
				}
				offset, x = le.Uint64(x), x[8:]
			}
		}
		if disk == 0xffff && (len(x) < 4 || le.Uint32(x) != 0) {
			return 0, errPluginSplitZIP
		}
		return int64(offset), nil
	}
	return 0, zip.ErrFormat
}

// Locate the end record (possibly followed by a comment). Multi-disk ZIPs
// may have a readable directory and even contain complete individual files.
func pluginZIPDirectory(file io.ReaderAt, size int64) (int64, error) {
	tail := make([]byte, min(size, 22+65535))
	base := size - int64(len(tail))
	if _, err := file.ReadAt(tail, base); err != nil {
		return 0, err
	}
	le := binary.LittleEndian
	i := bytes.LastIndex(tail, []byte("PK\x05\x06"))
	if i < 0 || len(tail)-i < 22 {
		return 0, zip.ErrFormat
	}
	end := tail[i:]
	if le.Uint32(end[4:]) != 0 || le.Uint16(end[8:]) != le.Uint16(end[10:]) {
		return 0, errPluginSplitZIP
	}
	count, offset := uint64(le.Uint16(end[10:])), uint64(le.Uint32(end[16:]))
	var loc [20]byte
	if _, err := file.ReadAt(loc[:], base+int64(i)-20); err == nil && string(loc[:4]) == "PK\x06\x07" {
		if le.Uint32(loc[4:]) != 0 || le.Uint32(loc[16:]) != 1 {
			return 0, errPluginSplitZIP
		}
		var record [56]byte
		if _, err := file.ReadAt(record[:], int64(le.Uint64(loc[8:]))); err != nil || string(record[:4]) != "PK\x06\x06" {
			return 0, zip.ErrFormat
		}
		if le.Uint64(record[16:]) != 0 || le.Uint64(record[24:]) != le.Uint64(record[32:]) {
			return 0, errPluginSplitZIP
		}
		count, offset = le.Uint64(record[32:]), le.Uint64(record[48:])
	}
	if count > maxPluginEntries || offset >= uint64(size) {
		return 0, errors.New("ZIP 条目数超限或目录无效")
	}
	return int64(offset), nil
}

func checkPluginZIPHeader(file io.ReaderAt, pos int64, f *zip.File) error {
	var h [30]byte
	le := binary.LittleEndian
	if _, err := file.ReadAt(h[:], pos); err != nil || string(h[:4]) != "PK\x03\x04" {
		return zip.ErrFormat
	}
	if (f.Flags|le.Uint16(h[6:]))&0x2041 != 0 || f.Method == 99 {
		return errors.New("不支持加密 ZIP 插件包")
	}
	if int(le.Uint16(h[26:])) != len(f.Name) || le.Uint16(h[8:]) != f.Method {
		return zip.ErrFormat
	}
	data := make([]byte, len(f.Name)+int(le.Uint16(h[28:])))
	if _, err := file.ReadAt(data, pos+30); err != nil || string(data[:len(f.Name)]) != f.Name {
		return zip.ErrFormat
	}
	// DOS volume, device and reparse attributes, Unix links/special types,
	// and PKWARE/ASi Unix extra fields carrying link targets.
	kind := f.ExternalAttrs >> 28
	if f.ExternalAttrs&0x448 != 0 || (kind != 0 && kind != 4 && kind != 8) || (!f.Mode().IsRegular() && f.Mode().Type() != os.ModeDir) {
		return errors.New("ZIP 插件包不支持链接或特殊文件")
	}
	for _, extra := range [][]byte{f.Extra, data[len(f.Name):]} {
		for len(extra) > 0 {
			if len(extra) < 4 || int(le.Uint16(extra[2:])) > len(extra)-4 {
				return zip.ErrFormat
			}
			id, n := le.Uint16(extra), int(le.Uint16(extra[2:]))
			x := extra[4 : 4+n]
			switch id {
			case 0x000d:
				if n > 12 {
					return errors.New("ZIP 插件包不支持 Unix 链接或设备")
				}
			case 0x756e:
				if n != 14 || (le.Uint16(x[4:])&0170000 != 0100000 && le.Uint16(x[4:])&0170000 != 0040000) {
					return errors.New("ZIP 插件包不支持 Unix 链接或特殊文件")
				}
			case 0x9901, 0x0017:
				return errors.New("不支持加密 ZIP 插件包")
			}
			extra = extra[4+n:]
		}
	}
	return nil
}
