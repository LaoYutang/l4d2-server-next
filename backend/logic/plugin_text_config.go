package logic

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"l4d2-manager-next/consts"
	"os"
	"path"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/text/encoding/simplifiedchinese"
)

const MaxPluginTextConfigBytes = 512 << 10

var (
	ErrPluginConfigUnavailable = errors.New("仅可编辑已启用且有源文件的插件配置")
	ErrPluginConfigPath        = errors.New("文件不属于该插件的可编辑配置")
	ErrPluginConfigConflict    = errors.New("配置已被修改，请重新读取；当前草稿已保留")
	ErrPluginConfigNotEditable = errors.New("配置不是可编辑文本或超过 512 KiB")
)

type PluginTextFile struct {
	Path     string   `json:"path"`
	Size     int64    `json:"size"`
	Editable bool     `json:"editable"`
	Error    string   `json:"error,omitempty"`
	SharedBy []string `json:"shared_by,omitempty"`
}

type PluginTextConfig struct {
	PluginTextFile
	Content  string `json:"content"`
	Encoding string `json:"encoding"`
	BOM      bool   `json:"bom"`
	Newline  string `json:"newline"`
	Revision string `json:"revision"`
}

type PluginTextBackup struct {
	Path     string `json:"path" yaml:"path"`
	Content  string `json:"content" yaml:"content"`
	Encoding string `json:"encoding" yaml:"encoding"`
	BOM      bool   `json:"bom,omitempty" yaml:"bom,omitempty"`
	Newline  string `json:"newline,omitempty" yaml:"newline,omitempty"`
}

func readPluginTextFile(game *os.Root, p string) (PluginTextConfig, os.FileMode, error) {
	result := PluginTextConfig{PluginTextFile: PluginTextFile{Path: p, Editable: true}, Encoding: "utf-8", Newline: "lf"}
	if err := checkPluginFile(game, p, false); err != nil {
		return result, 0, err
	}
	f, err := game.Open(p)
	if err != nil {
		return result, 0, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return result, 0, err
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxPluginTextConfigBytes+1))
	if err != nil {
		return result, 0, err
	}
	if len(raw) > MaxPluginTextConfigBytes {
		return result, 0, ErrPluginConfigNotEditable
	}
	result.Size = int64(len(raw))
	result.Revision = fmt.Sprintf("%x", sha256.Sum256(raw))
	result.BOM = bytes.HasPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	text := raw
	if result.BOM {
		text = text[3:]
	}
	if !utf8.Valid(text) {
		if result.BOM {
			return result, 0, ErrPluginConfigNotEditable
		}
		decoded, err := simplifiedchinese.GBK.NewDecoder().Bytes(text)
		if err != nil {
			return result, 0, ErrPluginConfigNotEditable
		}
		roundtrip, err := simplifiedchinese.GBK.NewEncoder().Bytes(decoded)
		if err != nil || !bytes.Equal(text, roundtrip) {
			return result, 0, ErrPluginConfigNotEditable
		}
		result.Encoding = "gbk"
		text = decoded
	}
	for _, r := range string(text) {
		if (unicode.IsControl(r) && r != '\r' && r != '\n' && r != '\t') || r == utf8.RuneError {
			return result, 0, ErrPluginConfigNotEditable
		}
	}
	if bytes.Contains(text, []byte("\r\n")) {
		result.Newline = "crlf"
	} else if bytes.Contains(text, []byte("\r")) {
		result.Newline = "cr"
	}
	result.Content = string(text)
	return result, info.Mode().Perm(), nil
}

func normalizePluginLines(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
}

// Browser editors normalize CRLF and CR to LF. Reuse each existing
// physical separator, then use the file's convention for additional lines.
func pluginTextWithLineEndings(content string, current PluginTextConfig) string {
	original := current.Content
	if !strings.Contains(original, "\r") {
		return normalizePluginLines(content)
	}
	fallback := "\r\n"
	if current.Newline == "cr" {
		fallback = "\r"
	}
	var out strings.Builder
	for line := range strings.SplitAfterSeq(normalizePluginLines(content), "\n") {
		if !strings.HasSuffix(line, "\n") {
			out.WriteString(line)
			break
		}
		out.WriteString(strings.TrimSuffix(line, "\n"))
		i := strings.IndexAny(original, "\r\n")
		if i < 0 {
			out.WriteString(fallback)
			continue
		}
		end := i + 1
		if strings.HasPrefix(original[i:], "\r\n") {
			end++
		}
		// Clearing a line between a lone CR and LF must not join them
		// into one CRLF and silently remove the empty line.
		if original[i] == '\n' && strings.HasSuffix(out.String(), "\r") {
			out.WriteByte('\r')
		}
		out.WriteString(original[i:end])
		original = original[end:]
	}
	return out.String()
}

func encodePluginText(content, encoding, newline string, bom bool) ([]byte, error) {
	// Preserve physical line endings from backups. Textareas send normalized LF.
	switch newline {
	case "crlf", "cr", "lf", "":
	default:
		return nil, ErrPluginConfigNotEditable
	}
	if !strings.Contains(content, "\r") {
		if newline == "crlf" {
			content = strings.ReplaceAll(content, "\n", "\r\n")
		}
		if newline == "cr" {
			content = strings.ReplaceAll(content, "\n", "\r")
		}
	}
	return encodePluginTextExact(content, encoding, bom)
}

func encodePluginTextExact(content, encoding string, bom bool) ([]byte, error) {
	if !utf8.ValidString(content) || strings.HasPrefix(content, "\ufeff") {
		return nil, ErrPluginConfigNotEditable
	}
	for _, r := range content {
		if r == utf8.RuneError || unicode.IsControl(r) && r != '\r' && r != '\n' && r != '\t' {
			return nil, ErrPluginConfigNotEditable
		}
	}
	var raw []byte
	switch encoding {
	case "utf-8":
		raw = []byte(content)
		if bom {
			raw = append([]byte{0xef, 0xbb, 0xbf}, raw...)
		}
	case "gbk":
		if bom {
			return nil, ErrPluginConfigNotEditable
		}
		var err error
		raw, err = simplifiedchinese.GBK.NewEncoder().Bytes([]byte(content))
		if err != nil {
			return nil, fmt.Errorf("%w，包含 GBK 无法表示的字符", ErrPluginConfigNotEditable)
		}
		// Do not replace a file if the next read would decode it differently.
		decoded, err := simplifiedchinese.GBK.NewDecoder().Bytes(raw)
		if err != nil || string(decoded) != content || (utf8.Valid(raw) && string(raw) != content) {
			return nil, ErrPluginConfigNotEditable
		}
	default:
		return nil, ErrPluginConfigNotEditable
	}
	if len(raw) > MaxPluginTextConfigBytes {
		return nil, ErrPluginConfigNotEditable
	}
	return raw, nil
}

func atomicPluginTextWrite(game *os.Root, p string, raw []byte, mode os.FileMode) error {
	if err := checkPluginFile(game, p, true); err != nil {
		return err
	}
	if err := game.MkdirAll(path.Dir(p), 0755); err != nil {
		return err
	}
	temp := path.Join(path.Dir(p), ".manager-config-"+uuid.NewString()+".tmp")
	f, err := game.OpenFile(temp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer game.Remove(temp)
	if err := f.Chmod(mode); err != nil {
		f.Close()
		return err
	}
	_, writeErr := f.Write(raw)
	if writeErr == nil {
		writeErr = f.Sync()
	}
	if err := errors.Join(writeErr, f.Close()); err != nil {
		return err
	}
	if err := checkPluginFile(game, p, true); err != nil {
		return err
	}
	return game.Rename(temp, p)
}

// Do not allow a draft from another file or an earlier installation to
// overwrite a freshly deployed config, even if its initial bytes match.
func (s *pluginConfigScope) editorRevision(c PluginTextConfig) string {
	sum := sha256.Sum256([]byte(s.deployment + "\x00" + c.Path + "\x00" + c.Revision))
	return fmt.Sprintf("%x", sum)
}

// Recheck the deployment, ownership, file contents and editor mode for every
// operation. Never accept a client-provided mode or basename as authority.
func editPluginFile(name, p, expected string, standard bool, change func(PluginTextConfig) ([]byte, error)) (PluginTextConfig, error) {
	var empty PluginTextConfig
	if change != nil {
		release, err := beginPluginMutation()
		if err != nil {
			return empty, err
		}
		defer release()
	}
	defer acquirePluginOperation()()
	state, err := readPluginState()
	if err != nil {
		return empty, err
	}
	s, err := pluginConfigScopeFor(state, name)
	if err != nil {
		return empty, err
	}
	game, err := os.OpenRoot(consts.GamePath)
	if err != nil {
		return empty, err
	}
	defer game.Close()
	if !s.canListPath(game, p) {
		return empty, ErrPluginConfigPath
	}
	shared := s.sharedBy(p)
	// Execution also reads without a change callback. Only the raw viewer
	// may open a shared file, never the key/value or mutation paths.
	if len(shared) > 0 && (standard || change != nil || checkPluginFile(game, p, false) != nil) {
		return empty, ErrPluginConfigPath
	}
	current, mode, err := readPluginTextFile(game, p)
	if err != nil {
		return empty, err
	}
	if len(shared) > 0 {
		current.Editable = false
		current.SharedBy = shared
		current.Error = sharedPluginConfigMessage
		current.Revision = ""
		return current, nil
	}
	original := current.Revision
	current.Revision = s.editorRevision(current)
	if change != nil && expected != current.Revision {
		return empty, ErrPluginConfigConflict
	}
	if (len(s.cvars(current)) > 0) != standard {
		return empty, ErrPluginConfigPath
	}
	if change == nil {
		return current, nil
	}
	raw, err := change(current)
	if err != nil {
		return empty, err
	}
	digest := fmt.Sprintf("%x", sha256.Sum256(raw))
	if digest == original {
		return current, nil
	}
	// The panel serializes its writes, but a plugin may also update live files.
	if disk, _, err := readPluginTextFile(game, p); err != nil || disk.Revision != original {
		return empty, ErrPluginConfigConflict
	}
	if err := atomicPluginTextWrite(game, p, raw, mode); err != nil {
		return empty, err
	}
	updated, _, err := readPluginTextFile(game, p)
	if err != nil {
		return empty, err
	}
	if updated.Revision != digest {
		return empty, ErrPluginConfigConflict
	}
	updated.Revision = s.editorRevision(updated)
	return updated, nil
}

func ReadPluginTextConfig(name, p string) (PluginTextConfig, error) {
	return editPluginFile(name, p, "", false, nil)
}

func UpdatePluginTextConfig(name, p, content, expectedRevision string) (PluginTextConfig, error) {
	return editPluginFile(name, p, expectedRevision, false, func(current PluginTextConfig) ([]byte, error) {
		return encodePluginTextExact(pluginTextWithLineEndings(content, current), current.Encoding, current.BOM)
	})
}

func SavePluginConfig(name, p, expectedRevision string, updates map[string]string) (PluginConfigFile, error) {
	c, err := editPluginFile(name, p, expectedRevision, true, func(current PluginTextConfig) ([]byte, error) {
		return renderPluginConfigFile(current, updates)
	})
	if err != nil {
		return PluginConfigFile{}, err
	}
	return pluginKeyValueFile(c, strictPluginCvars(c.Content)), nil
}

func renderPluginConfigFile(config PluginTextConfig, updates map[string]string) ([]byte, error) {
	content, err := renderStrictPluginCvars(config.Content, updates)
	if err != nil {
		return nil, err
	}
	return encodePluginTextExact(content, config.Encoding, config.BOM)
}
