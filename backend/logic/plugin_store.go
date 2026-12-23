package logic

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const (
	StorePluginDownloadConcurrency = 3
	storeTaskTimeout               = 45 * time.Minute
)

type StorePluginDownloadStatus string

const (
	StorePluginDownloadStatusPending     StorePluginDownloadStatus = "pending"
	StorePluginDownloadStatusDownloading StorePluginDownloadStatus = "downloading"
	StorePluginDownloadStatusCompleted   StorePluginDownloadStatus = "completed"
	StorePluginDownloadStatusFailed      StorePluginDownloadStatus = "failed"
	StorePluginDownloadStatusCancelled   StorePluginDownloadStatus = "cancelled"
)

type StorePluginDownloadProgress struct {
	Name       string                    `json:"name"`
	Repo       string                    `json:"repo"`
	Status     StorePluginDownloadStatus `json:"status"`
	Downloaded int64                     `json:"downloaded"`
	Total      int64                     `json:"total"`
	Message    string                    `json:"message"`
}

type storePluginDownloadTask struct {
	source     storeSource
	pkg        storePackage
	ctx        context.Context
	cancel     context.CancelFunc
	mu         sync.Mutex
	progress   StorePluginDownloadProgress
	committing bool
}

var (
	storeDownloadTaskMut   sync.Mutex
	storeDownloadTasks     = make(map[string]*storePluginDownloadTask)
	storeDownloadSemaphore = make(chan struct{}, StorePluginDownloadConcurrency)
)

func getStoreDownloadTaskKey(repo, name string) string {
	return normalizeStoreRepo(repo) + "\x00" + name
}

func (t *storePluginDownloadTask) snapshot() StorePluginDownloadProgress {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.progress
}

func activeStoreDownload(status StorePluginDownloadStatus) bool {
	return status == StorePluginDownloadStatusPending || status == StorePluginDownloadStatusDownloading
}

func (t *storePluginDownloadTask) setProgress(n int64, message string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.progress.Status = StorePluginDownloadStatusDownloading
	t.progress.Downloaded = n
	t.progress.Message = message
}

func CleanDownloadTemp() {
	os.RemoveAll(filepath.Join(getStorePath(), DownloadTempDir))
}

func StartStorePluginDownload(ctx context.Context, name, proxy, repo string) (StorePluginDownloadProgress, error) {
	s, err := newStoreSource(repo, proxy)
	if err != nil {
		return StorePluginDownloadProgress{}, err
	}
	p, err := s.findPackage(ctx, name)
	if err != nil {
		return StorePluginDownloadProgress{}, err
	}
	defer acquirePluginOperation()()
	if _, err := os.Lstat(filepath.Join(getStorePath(), name)); !os.IsNotExist(err) {
		return StorePluginDownloadProgress{}, fmt.Errorf("插件 %s 已存在或不可访问", name)
	}

	key := getStoreDownloadTaskKey(s.repo, name)
	storeDownloadTaskMut.Lock()
	defer storeDownloadTaskMut.Unlock()
	if existing := storeDownloadTasks[key]; existing != nil {
		if progress := existing.snapshot(); activeStoreDownload(progress.Status) {
			return progress, nil
		}
	}
	for _, existing := range storeDownloadTasks {
		if existing.pkg.Name == name && activeStoreDownload(existing.snapshot().Status) {
			return StorePluginDownloadProgress{}, fmt.Errorf("插件 %s 正在下载", name)
		}
	}
	taskCtx, cancel := context.WithCancel(context.Background())
	progress := StorePluginDownloadProgress{
		Name: name, Repo: s.repo, Status: StorePluginDownloadStatusPending,
		Total: p.Size, Message: "等待下载",
	}
	task := &storePluginDownloadTask{source: s, pkg: p, ctx: taskCtx, cancel: cancel, progress: progress}
	storeDownloadTasks[key] = task
	go task.run()
	return progress, nil
}

func ListStorePluginDownloadProgress(repo string) []StorePluginDownloadProgress {
	repo = normalizeStoreRepo(repo)
	storeDownloadTaskMut.Lock()
	defer storeDownloadTaskMut.Unlock()
	progress := make([]StorePluginDownloadProgress, 0)
	for _, task := range storeDownloadTasks {
		if task.source.repo == repo {
			progress = append(progress, task.snapshot())
		}
	}
	return progress
}

func CancelStorePluginDownload(name, repo string) (StorePluginDownloadProgress, error) {
	storeDownloadTaskMut.Lock()
	task := storeDownloadTasks[getStoreDownloadTaskKey(repo, name)]
	storeDownloadTaskMut.Unlock()
	if task == nil {
		return StorePluginDownloadProgress{}, errors.New("下载任务不存在")
	}
	task.mu.Lock()
	defer task.mu.Unlock()
	if task.committing || !activeStoreDownload(task.progress.Status) {
		return task.progress, errors.New("插件已在入库或下载任务已结束")
	}
	task.cancel()
	task.progress.Message = "正在取消"
	return task.progress, nil
}

func (t *storePluginDownloadTask) run() {
	defer t.cancel()
	err := t.install()
	t.mu.Lock()
	defer t.mu.Unlock()
	switch {
	case err == nil:
		t.progress.Status, t.progress.Message = StorePluginDownloadStatusCompleted, "插件下载成功"
	case t.ctx.Err() != nil:
		t.progress.Status, t.progress.Message = StorePluginDownloadStatusCancelled, "下载已取消"
	default:
		t.progress.Status, t.progress.Message = StorePluginDownloadStatusFailed, err.Error()
	}
}

func (t *storePluginDownloadTask) install() error {
	ctx, cancel := context.WithTimeout(t.ctx, storeTaskTimeout)
	defer cancel()
	select {
	case storeDownloadSemaphore <- struct{}{}:
		defer func() { <-storeDownloadSemaphore }()
	case <-ctx.Done():
		return ctx.Err()
	}
	if err := os.MkdirAll(getStorePath(), 0755); err != nil {
		return err
	}
	root, err := os.OpenRoot(getStorePath())
	if err != nil {
		return err
	}
	defer root.Close()
	if err = root.MkdirAll(DownloadTempDir, 0700); err != nil {
		return err
	}
	if info, err := root.Lstat(DownloadTempDir); err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return errors.New("无效的插件下载暂存目录")
	}
	dir := filepath.Join(DownloadTempDir, uuid.NewString())
	if err = root.Mkdir(dir, 0700); err != nil {
		return err
	}
	defer root.RemoveAll(dir)
	zipFile, err := root.OpenFile(filepath.Join(dir, "package.zip"), os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer zipFile.Close()
	if err = t.download(ctx, zipFile); err != nil {
		return err
	}
	t.setProgress(t.pkg.Size, "解压中")
	stage := filepath.Join(dir, "plugin")
	if err = root.Mkdir(stage, 0755); err != nil {
		return err
	}
	dest, err := root.OpenRoot(stage)
	if err != nil {
		return err
	}
	err = extractStorePackage(ctx, zipFile, t.pkg.Size, dest)
	dest.Close()
	if err != nil {
		return err
	}

	// Once the final move starts, a cancellation must never report success.
	t.mu.Lock()
	if err = ctx.Err(); err == nil {
		t.committing = true
		t.progress.Message = "正在入库"
	}
	t.mu.Unlock()
	if err != nil {
		return err
	}
	return commitDownloadedPlugin(ctx, filepath.Join(getStorePath(), stage), t.pkg.Name)
}

func (t *storePluginDownloadTask) download(ctx context.Context, file *os.File) error {
	var err error
	for attempt := 0; attempt < 3; attempt++ {
		if attempt > 0 {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(time.Second):
			}
		}
		if err = file.Truncate(0); err != nil {
			return err
		}
		if _, err = file.Seek(0, io.SeekStart); err != nil {
			return err
		}
		t.setProgress(0, "下载中")
		if err = t.downloadOnce(ctx, file); err == nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
	}
	return fmt.Errorf("下载插件失败: %w", err)
}

// Reset the stall deadline on body progress. The task deadline still bounds all retries.
func (t *storePluginDownloadTask) downloadOnce(ctx context.Context, file *os.File) error {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	body, err := t.source.get(ctx, t.pkg.DownloadURL)
	if err != nil {
		return err
	}
	defer body.Close()
	const idle = 60 * time.Second
	timer := time.AfterFunc(idle, func() { cancel(errors.New("下载长时间无进展")) })
	defer timer.Stop()
	hash := sha256.New()
	reader := io.LimitReader(body, t.pkg.Size+1)
	buf := make([]byte, 64<<10)
	var written int64
	for {
		n, readErr := reader.Read(buf)
		if n > 0 {
			timer.Reset(idle)
			written += int64(n)
			if written > t.pkg.Size {
				return errors.New("下载大小超过清单声明")
			}
			if _, err = file.Write(buf[:n]); err != nil {
				return err
			}
			hash.Write(buf[:n])
			t.setProgress(written, "下载中")
		}
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if written != t.pkg.Size {
		return fmt.Errorf("ZIP 大小不匹配，实际 %d，预期 %d", written, t.pkg.Size)
	}
	if !strings.EqualFold(fmt.Sprintf("%x", hash.Sum(nil)), t.pkg.SHA256) {
		return errors.New("ZIP SHA-256 校验失败")
	}
	return nil
}
