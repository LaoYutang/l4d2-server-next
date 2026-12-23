package logic

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/nwaples/rardecode/v2"
)

// 合成样本的首个配置文件使用 Huffman 压缩，其余文本直接存储，方便构造后续 CRC 错误。
func TestPluginRARUpload(t *testing.T) {
	for _, tc := range []struct {
		fixture, upload string
		want            map[string]string
	}{
		{"rar4-multi.rar", "Batch.RAR", map[string]string{
			"Alpha/left4dead2/cfg/中文.cfg":  strings.Repeat("// Alpha\n", 12), // RAR4 GBK 文件名
			"Alpha/LICENSE":                "Alpha license\n",
			"Beta/README.md":               "Beta readme\n",
			"Beta/left4dead2/cfg/beta.cfg": "// Beta\n",
		}},
		{"rar5-single.rar", "Demo.zip", map[string]string{
			"Demo/left4dead2/cfg/中文.cfg": strings.Repeat("// Demo\n", 12),
			"Demo/README.md":             "Demo readme\n",
			"Demo/LICENSE":               "Demo license\n",
		}},
	} {
		t.Run(tc.fixture, func(t *testing.T) {
			store, _ := setupPluginTestPaths(t)
			data := mustReadPluginFile(t, filepath.Join("testdata/plugin_archive", tc.fixture))
			if err := UploadPlugin(bytes.NewReader(data), int64(len(data)), tc.upload); err != nil {
				t.Fatal(err)
			}
			for name, want := range tc.want {
				if got := string(mustReadPluginFile(t, filepath.Join(store, name))); got != want {
					t.Errorf("%s = %q, want %q", name, got, want)
				}
			}
		})
	}
}

func TestPluginRAR4GBKTrailByte(t *testing.T) {
	store, _ := setupPluginTestPaths(t)
	data := mustReadPluginFile(t, "testdata/plugin_archive/rar4-multi.rar")
	// 7 字节签名 + 13 字节主头，首个文件名中的“中”换为 GBK “奬”。
	header := data[20:]
	header = header[:binary.LittleEndian.Uint16(header[5:])]
	pos := bytes.Index(header, []byte{0xd6, 0xd0})
	if pos < 0 {
		t.Fatal("missing GBK fixture name")
	}
	copy(header[pos:], []byte{0x8a, 0x5c})
	binary.LittleEndian.PutUint16(header, uint16(crc32.ChecksumIEEE(header[2:])))
	if err := UploadPlugin(bytes.NewReader(data), int64(len(data)), "GBK.rar"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(store, "Alpha/left4dead2/cfg/奬文.cfg")); err != nil {
		t.Fatal(err)
	}
}

func TestPluginRARRejectsUnsafeOrIncomplete(t *testing.T) {
	r4 := mustReadPluginFile(t, "testdata/plugin_archive/rar4-multi.rar")
	r5 := mustReadPluginFile(t, "testdata/plugin_archive/rar5-single.rar")
	// 修改主头标志并更新 CRC。末卷可以包含完整文件，解码器不会主动索要下一卷。
	withFlags4 := func(flags byte) []byte {
		data := bytes.Clone(r4)
		main := data[7:20]
		main[3] |= flags
		binary.LittleEndian.PutUint16(main, uint16(crc32.ChecksumIEEE(main[2:])))
		return data
	}
	withFlags5 := func(flags byte) []byte {
		data := bytes.Clone(r5)
		main := data[8:16]
		main[7] |= flags
		binary.LittleEndian.PutUint32(main, crc32.ChecksumIEEE(main[4:]))
		return data
	}
	const plain = 0100644
	for _, tc := range []struct {
		name string
		data []byte
		want string
	}{
		{"rar4-last-volume", withFlags4(1), "分卷"},
		{"rar5-last-volume", withFlags5(1), "分卷"},
		{"rar4-encrypted", withFlags4(0x80), "加密"},
		{"rar5-encrypted", pluginRAR5Member(plain, 0, append([]byte{36, 1}, make([]byte, 35)...)), "加密"},
		{"rar4-missing-end", r4[:len(r4)-7], ""},
		{"rar5-missing-end", r5[:len(r5)-8], ""},
		{"rar4-late-crc", bytes.Replace(r4, []byte("// Beta"), []byte("// Fail"), 1), ""},
		{"rar5-late-crc", bytes.Replace(r5, []byte("license"), []byte("corrupt"), 1), ""},
		{"rar5-unix-link", pluginRAR5Member(0120777, 0, nil), "链接"},
		{"rar5-pipe", pluginRAR5Member(0010644, 0, nil), "特殊文件"},
		{"rar5-hardlink", pluginRAR5Member(plain, 0, []byte{5, 5, rardecode.LinkTypeHardLink, 0, 1, 'x'}), "链接"},
		{"rar5-junction", pluginRAR5Member(plain, 0, []byte{5, 5, rardecode.LinkTypeWindowsJunction, 1, 1, 'x'}), "链接"},
		{"rar5-dictionary", pluginRAR5Member(plain, 10<<10|0xc0, nil), "字典"}, // 固实 128 MiB，分配前拒绝
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, _ := setupPluginTestPaths(t)
			err := UploadPlugin(bytes.NewReader(tc.data), int64(len(tc.data)), "Bad.rar")
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected rejection containing %q, got %v", tc.want, err)
			}
			if files, err := os.ReadDir(store); err != nil || len(files) != 0 {
				t.Fatalf("failed RAR import changed library: %v, %v", files, err)
			}
		})
	}
}

// 构造单个空 Unix 文件，按需附加重定向、加密等记录。
func pluginRAR5Member(mode, compression uint64, extra []byte) []byte {
	out := []byte("Rar!\x1a\x07\x01\x00")
	block := func(data []byte) {
		header := append(binary.AppendUvarint(nil, uint64(len(data))), data...)
		out = binary.LittleEndian.AppendUint32(out, crc32.ChecksumIEEE(header))
		out = append(out, header...)
	}
	block([]byte{1, 0, 0})
	body := []byte{2, 0}
	if len(extra) > 0 {
		body[1] = 1
		body = append(body, byte(len(extra)))
	}
	body = binary.AppendUvarint(append(body, 0, 0), mode)
	body = binary.AppendUvarint(body, compression)
	const name = "left4dead2/file"
	body = append(body, 1, byte(len(name)))
	body = append(body, name...)
	block(append(body, extra...))
	block([]byte{5, 0, 0})
	return out
}
