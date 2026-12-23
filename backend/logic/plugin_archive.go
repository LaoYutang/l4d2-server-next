package logic

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/google/uuid"
)

const (
	MaxPluginUploadBytes = 512 << 20
	maxPluginEntries     = 20000
	maxPluginExpanded    = 1 << 30
	maxPluginDictionary  = 64 << 20
)

// One decoder at a time. Store downloads and other panel operations can continue
// during decompression. Only the final publication uses the plugin operation lock.
var pluginDecoder = make(chan struct{}, 1)

func UploadPlugin(file io.ReaderAt, size int64, filename string) error {
	return UploadPluginContext(context.Background(), file, size, filename)
}

func UploadPluginContext(ctx context.Context, file io.ReaderAt, size int64, filename string) (err error) {
	if size <= 0 || size > MaxPluginUploadBytes {
		return errors.New("插件压缩包为空或超过 512 MiB")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case pluginDecoder <- struct{}{}:
		defer func() { <-pluginDecoder }()
	case <-ctx.Done():
		return ctx.Err()
	}
	storePath := getStorePath()
	if err = os.MkdirAll(storePath, 0755); err != nil {
		return err
	}
	store, err := os.OpenRoot(storePath)
	if err != nil {
		return err
	}
	defer store.Close()
	stage := ".upload-" + uuid.NewString()
	if err = store.Mkdir(stage, 0700); err != nil {
		return err
	}
	defer func() {
		if cleanup := store.RemoveAll(stage); cleanup != nil {
			if err != nil {
				err = errors.Join(err, cleanup)
			} else {
				// Registration already succeeded. A retry would report a duplicate.
				log.Printf("清理插件上传暂存目录失败: %v", cleanup)
			}
		}
	}()
	if err = decodePluginArchive(ctx, store, stage, file, size); err != nil {
		return err
	}
	plugins, err := inspectPluginUpload(store, filepath.Join(stage, "payload"), filename)
	if err != nil {
		return err
	}
	return publishPluginUpload(ctx, store, plugins)
}

type stagedPlugin struct {
	src  string
	meta PluginMetadata
}

// Inspect the directories actually extracted, so explicit and implicit directory
// entries have the same meaning for ZIP, 7z and RAR.
func inspectPluginUpload(store *os.Root, payload, filename string) ([]stagedPlugin, error) {
	entries, err := fs.ReadDir(store.FS(), filepath.ToSlash(payload))
	if err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, errors.New("插件压缩包为空或只有垃圾文件")
	}
	single := false
	for _, e := range entries {
		if e.IsDir() {
			single = e.Name() == "left4dead2"
			if !single {
				break
			}
		}
	}
	if single {
		name := strings.TrimSuffix(filename, filepath.Ext(filename))
		p, err := inspectStagedPlugin(store, payload, name, entries)
		if err != nil {
			return nil, err
		}
		return []stagedPlugin{p}, nil
	}
	plugins := make([]stagedPlugin, 0, len(entries))
	for _, e := range entries {
		if !e.IsDir() {
			return nil, fmt.Errorf("插件包根目录应包含 left4dead2/ 或 插件名/left4dead2/，发现 %s", e.Name())
		}
		src := filepath.Join(payload, e.Name())
		children, err := fs.ReadDir(store.FS(), filepath.ToSlash(src))
		if err != nil {
			return nil, err
		}
		p, err := inspectStagedPlugin(store, src, e.Name(), children)
		if err != nil {
			return nil, err
		}
		plugins = append(plugins, p)
	}
	return plugins, nil
}

func inspectStagedPlugin(store *os.Root, src, name string, entries []fs.DirEntry) (stagedPlugin, error) {
	if err := validatePluginName(name); err != nil {
		return stagedPlugin{}, err
	}
	hasGameDir := false
	for _, e := range entries {
		if e.Name() == "left4dead2" && e.IsDir() {
			hasGameDir = true
		} else if !isPluginRootDocument(e.Name(), e.Type()) {
			return stagedPlugin{}, fmt.Errorf("插件 %s 根目录仅允许 left4dead2/、Markdown 和 LICENSE，发现 %s", name, e.Name())
		}
	}
	if !hasGameDir {
		return stagedPlugin{}, fmt.Errorf("插件 %s 缺少 left4dead2 目录", name)
	}
	game, err := store.OpenRoot(filepath.Join(src, "left4dead2"))
	if err != nil {
		return stagedPlugin{}, err
	}
	defer game.Close()
	meta, _, err := scanPluginFiles(name, game)
	return stagedPlugin{src, meta}, err
}

func publishPluginUpload(ctx context.Context, store *os.Root, plugins []stagedPlugin) error {
	defer acquirePluginOperation()()
	state, err := readPluginState()
	if err != nil {
		return err
	}
	for _, p := range plugins {
		name := p.meta.Name
		if _, e := store.Lstat(name); !errors.Is(e, os.ErrNotExist) || strings.EqualFold(name, ConfigFileName) {
			return fmt.Errorf("插件 %s 已存在或不可访问", name)
		}
		state.setMetadata(p.meta)
		state.Sources[name] = "upload"
	}
	return moveStagedPlugins(ctx, store, plugins, state.save)
}

// Save the YAML once. On any move/save failure unwind only the directories
// moved by this operation, while observers still wait on the same lock.
func moveStagedPlugins(ctx context.Context, store *os.Root, plugins []stagedPlugin, save func() error) (err error) {
	moved := 0
	defer func() {
		for i := moved - 1; i >= 0; i-- {
			p := plugins[i]
			if undo := store.Rename(p.meta.Name, p.src); undo != nil {
				err = errors.Join(err, fmt.Errorf("回滚插件 %s 失败: %w", p.meta.Name, undo))
			}
		}
	}()
	for _, p := range plugins {
		if err = ctx.Err(); err != nil {
			return err
		}
		if err = store.Rename(p.src, p.meta.Name); err != nil {
			return err
		}
		moved++
	}
	if err = ctx.Err(); err != nil {
		return err
	}
	if err = save(); err == nil {
		moved = 0
	}
	return err
}

// Track implicit parents too: "a/b" and then a directory "a/" is valid,
// while "a/b" and a file "A" or an alternate parent "A/c" are ambiguous.
type pluginArchivePath struct {
	name          string
	dir, explicit bool
}

type pluginArchive struct {
	root     *os.Root
	paths    map[string]pluginArchivePath
	entries  int
	expanded int64
}

func (a *pluginArchive) checkPath(name string, dir bool) error {
	if len(name) > 4096 || strings.Count(name, "/") > 64 {
		return errors.New("插件路径过长或层级过深")
	}
	if a.paths == nil {
		a.paths = make(map[string]pluginArchivePath)
	}
	for p := name; p != "."; p = path.Dir(p) {
		key := strings.ToLower(p)
		isDir := p != name || dir
		old, ok := a.paths[key]
		if ok {
			if old.name != p || old.dir != isDir || (p == name && old.explicit) {
				return fmt.Errorf("插件路径重复或冲突: %s", name)
			}
			if p == name {
				old.explicit = true
				a.paths[key] = old
			}
			break
		}
		if len(a.paths) >= 2*maxPluginEntries {
			return errors.New("插件压缩包隐含目录过多")
		}
		a.paths[key] = pluginArchivePath{p, isDir, p == name}
	}
	return nil
}

func (a *pluginArchive) add(name string, mode os.FileMode, size int64, r io.Reader) error {
	a.entries++
	if a.entries > maxPluginEntries {
		return errors.New("插件压缩包条目超过 20000 个")
	}
	if size < 0 || size > maxPluginExpanded-a.expanded {
		return errors.New("插件解压大小未知或超过 1 GiB")
	}
	if !mode.IsRegular() && mode.Type() != os.ModeDir {
		return fmt.Errorf("插件不支持链接或特殊文件: %s", name)
	}
	name = strings.ReplaceAll(decodeZipName(name), "\\", "/")
	if mode.IsDir() {
		if size != 0 {
			return errors.New("插件目录包含异常数据")
		}
		name = strings.TrimSuffix(name, "/")
	}
	rel, err := cleanPluginPath(name)
	if err != nil {
		return err
	}
	if err = a.checkPath(rel, mode.IsDir()); err != nil {
		return err
	}
	junk := isJunkFile(rel) || (mode.IsDir() && rel == "__MACOSX")
	if mode.IsDir() {
		if junk {
			return nil
		}
		return a.root.MkdirAll(rel, 0755)
	}

	// Consume even ignored entries: they count against the actual output budget
	// and can carry checksum failures or be part of a solid stream.
	var w io.Writer = io.Discard
	var out *os.File
	if !junk {
		if err = a.root.MkdirAll(path.Dir(rel), 0755); err != nil {
			return err
		}
		out, err = a.root.OpenFile(rel, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644|mode.Perm()&0111)
		if err != nil {
			return err
		}
		w = out
	}
	n, err := io.Copy(w, io.LimitReader(r, size+1))
	if out != nil {
		err = errors.Join(err, out.Close())
	}
	if err != nil {
		return fmt.Errorf("解压 %s 失败: %w", rel, err)
	}
	if n != size {
		return fmt.Errorf("插件文件 %s 实际解压大小不匹配", rel)
	}
	a.expanded += n
	return nil
}
