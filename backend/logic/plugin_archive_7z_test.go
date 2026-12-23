package logic

import (
	"bytes"
	"encoding/binary"
	"hash/crc32"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf16"
)

func TestUploadPlugin7zSolid(t *testing.T) {
	// bsdtar --format 7zip -cf sample.7z left4dead2 README.md LICENSE
	// 仅含下列三个纯文本文件和目录，文件名及文件数据均由 LZMA 压缩。
	data, err := os.ReadFile("testdata/plugin_archive/sample.7z")
	if err != nil {
		t.Fatal(err)
	}
	store := t.TempDir()
	t.Setenv(PluginStorePathEnv, store)
	if err := UploadPlugin(bytes.NewReader(data), int64(len(data)), "示例.zip"); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]string{
		"left4dead2/addons/测试.txt": "Test plugin 7z",
		"README.md":                "# Example",
		"LICENSE":                  "Test license",
	} {
		got, err := os.ReadFile(filepath.Join(store, "示例", name))
		if err != nil || string(got) != want {
			t.Errorf("%s = %q, %v, want %q", name, got, err, want)
		}
	}
}

func TestUploadPlugin7zMultiple(t *testing.T) {
	// 7-Zip 23.01，固实 LZMA2。首个文件为应跳过的 .DS_Store。
	// 7z a -t7z -mtc=off -mtm=off -mta=off multi.7z TestOne TestTwo
	data, err := os.ReadFile("testdata/plugin_archive/multi.7z")
	if err != nil {
		t.Fatal(err)
	}
	store := t.TempDir()
	t.Setenv(PluginStorePathEnv, store)
	if err := UploadPlugin(bytes.NewReader(data), int64(len(data)), "multi.7z"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"TestOne", "TestTwo"} {
		base := filepath.Join(store, name)
		for file, want := range map[string]string{
			"left4dead2/addons/sample.txt": "Test plugin " + name,
			"left4dead2/addons/empty.dat":  "",
			"LICENSE":                      "Test license",
		} {
			got, err := os.ReadFile(filepath.Join(base, file))
			if err != nil || string(got) != want {
				t.Errorf("%s/%s = %q, %v, want %q", name, file, got, err, want)
			}
		}
		if entries, err := os.ReadDir(filepath.Join(base, "left4dead2", "data")); err != nil || len(entries) != 0 {
			t.Errorf("%s missing empty directory: %v, %v", name, entries, err)
		}
		if _, err := os.Stat(filepath.Join(base, ".DS_Store")); !os.IsNotExist(err) {
			t.Errorf("%s contains junk: %v", name, err)
		}
	}
}

// 单条目的 7z 测试包，数值均小于 128，使用单字节 UINT64。
// 明确构造编码器标志，分别覆盖文件头和文件内容的拒绝路径。
func testPlugin7z(coder, payload []byte, attributes uint32, encodedHeader bool) []byte {
	le := binary.LittleEndian
	streams := []byte{6, 0, 1, 9, byte(len(payload)), 0, 7, 11, 1, 0, 1} // PackInfo, UnpackInfo, Folder
	streams = append(streams, coder...)
	streams = append(streams, 12, 1, 10, 1) // CodersUnpackSize, CRC
	streams = le.AppendUint32(streams, crc32.ChecksumIEEE([]byte("x")))
	streams = append(streams, 0, 0)
	header := append([]byte{23}, streams...) // EncodedHeader
	if !encodedHeader {
		header = append([]byte{1, 4}, streams...) // Header, MainStreamsInfo
		name := utf16.Encode([]rune("left4dead2/x\x00"))
		header = append(header, 5, 1, 17, byte(1+2*len(name)), 0) // FilesInfo, Name
		for _, u := range name {
			header = le.AppendUint16(header, u)
		}
		header = append(header, 21, 6, 1, 0) // WinAttributes
		header = le.AppendUint32(header, attributes)
		header = append(header, 0, 0)
	}
	data := []byte("7z\xbc\xaf\x27\x1c\x00\x04\x00\x00\x00\x00")
	data = le.AppendUint64(data, uint64(len(payload)))
	data = le.AppendUint64(data, uint64(len(header)))
	data = le.AppendUint32(data, crc32.ChecksumIEEE(header))
	le.PutUint32(data[8:], crc32.ChecksumIEEE(data[12:]))
	return append(append(data, payload...), header...)
}

func TestUploadPlugin7zChecks(t *testing.T) {
	copyFile := func(attrs uint32) []byte { return testPlugin7z([]byte{1, 0}, []byte("x"), attrs, false) }
	aes := []byte{4, 6, 0xf1, 7, 1}
	largeLZMA := []byte{0x23, 3, 1, 1, 5, 0x5d, 0, 0, 0, 8} // 128 MiB
	for _, tc := range []struct {
		name    string
		data    []byte
		wantErr string
	}{
		{"Store", copyFile(0), ""},
		{"EncryptedHeader", testPlugin7z(aes, nil, 0, true), "加密"},
		{"EncryptedFile", testPlugin7z(aes, nil, 0, false), "加密"},
		{"HeaderDictionary", testPlugin7z(largeLZMA, nil, 0, true), "字典"},
		{"LZMA2Dictionary", testPlugin7z([]byte{0x21, 0x21, 1, 40}, nil, 0, false), "字典"},
		{"PPMdDictionary", testPlugin7z([]byte{0x23, 3, 4, 1, 5, 6, 0, 0, 0, 8}, nil, 0, false), "字典"},
		{"Symlink", copyFile(0xa1ff8000), "链接"},
		{"ReparsePoint", copyFile(0x400), "链接"},
		{"FIFO", copyFile(0x11ff8000), "特殊文件"},
		{"FirstVolume", copyFile(0)[:33], "分卷"},
		{"BadCRC", testPlugin7z([]byte{1, 0}, []byte("y"), 0, false), "校验"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := t.TempDir()
			t.Setenv(PluginStorePathEnv, store)
			err := UploadPlugin(bytes.NewReader(tc.data), int64(len(tc.data)), "example.7z")
			path := filepath.Join(store, "example")
			if tc.wantErr == "" {
				if err != nil {
					t.Fatal(err)
				}
				if b, err := os.ReadFile(filepath.Join(path, "left4dead2/x")); err != nil || string(b) != "x" {
					t.Fatalf("extracted payload = %q, %v", b, err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
				t.Fatalf("UploadPlugin() = %v, want error containing %q", err, tc.wantErr)
			}
			if _, err := os.Stat(path); !os.IsNotExist(err) {
				t.Fatalf("unexpected plugin after rejected upload: %v", err)
			}
		})
	}
}
