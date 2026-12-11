package logic

import (
	"bytes"
	"errors"
	"fmt"
	"l4d2-manager-next/consts"
	"log"
	"os"

	"github.com/google/uuid"
)

// MigrateWholeBackupStorage checks for a legacy YAML file before serving requests.
func MigrateWholeBackupStorage() error {
	backupMutex.Lock()
	defer backupMutex.Unlock()

	data, err := readWholeBackupStorage(true)
	if err != nil || data == nil {
		return err
	}
	if _, err := decodeBackupConfig(data); err != nil {
		return fmt.Errorf("读取管理器数据目录中的 %s: %w", BackupFileName, err)
	}
	return nil
}

func readWholeBackupStorage(reportConflict bool) ([]byte, error) {
	data, _, err := readBackupStorageFile(consts.ManagerDataPath, BackupFileName)
	if err == nil {
		if reportConflict {
			legacy, _, legacyErr := readBackupStorageFile(getStorePath(), BackupFileName)
			switch {
			case legacyErr == nil:
				reportWholeBackupConflict(data, legacy)
			case !errors.Is(legacyErr, os.ErrNotExist):
				log.Printf("备份存储 %s 的旧文件不可读，使用管理器数据目录中的文件: %v", BackupFileName, legacyErr)
			}
		}
		return data, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("读取管理器数据目录中的 %s: %w", BackupFileName, err)
	}

	legacy, mode, err := readBackupStorageFile(getStorePath(), BackupFileName)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("读取旧备份存储 %s: %w", BackupFileName, err)
	}
	if _, err := decodeBackupConfig(legacy); err != nil {
		return nil, fmt.Errorf("旧备份存储 %s 校验失败: %w", BackupFileName, err)
	}
	if err := copyWholeBackupIfAbsent(legacy, mode&backupFileMode); err != nil && !errors.Is(err, os.ErrExist) {
		return nil, fmt.Errorf("复制旧备份存储 %s: %w", BackupFileName, err)
	}

	// Another process may have published a destination while this one copied.
	data, _, err = readBackupStorageFile(consts.ManagerDataPath, BackupFileName)
	if err != nil {
		return nil, fmt.Errorf("读取管理器数据目录中的 %s: %w", BackupFileName, err)
	}
	if reportConflict {
		reportWholeBackupConflict(data, legacy)
	}
	return data, nil
}

func reportWholeBackupConflict(data, legacy []byte) {
	if !bytes.Equal(data, legacy) {
		log.Printf("备份存储 %s 的新旧文件内容不同，使用 %s，保留插件库中的旧文件",
			BackupFileName, getBackupPath())
	}
}

func readBackupStorageFile(dir, name string) ([]byte, os.FileMode, error) {
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, 0, err
	}
	defer root.Close()
	if err := checkPluginFile(root, name, false); err != nil {
		return nil, 0, err
	}
	info, err := root.Stat(name)
	if err != nil {
		return nil, 0, err
	}
	data, err := root.ReadFile(name)
	return data, info.Mode().Perm(), err
}

func saveBackupStorageFile(filename string, data []byte, mode os.FileMode) error {
	if err := consts.EnsureManagerDataPath(); err != nil {
		return err
	}
	root, err := os.OpenRoot(consts.ManagerDataPath)
	if err != nil {
		return err
	}
	defer root.Close()
	if info, err := root.Lstat(filename); err == nil {
		mode &= info.Mode().Perm()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return atomicPluginTextWrite(root, filename, data, mode)
}

func copyWholeBackupIfAbsent(data []byte, mode os.FileMode) error {
	if err := consts.EnsureManagerDataPath(); err != nil {
		return err
	}
	root, err := os.OpenRoot(consts.ManagerDataPath)
	if err != nil {
		return err
	}
	defer root.Close()
	staged := ".manager-backup-" + uuid.NewString() + ".tmp"
	file, err := root.OpenFile(staged, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	defer root.Remove(staged)
	if err := file.Chmod(mode); err != nil {
		file.Close()
		return err
	}
	_, err = file.Write(data)
	if err == nil {
		err = file.Sync()
	}
	if err := errors.Join(err, file.Close()); err != nil {
		return err
	}

	// Linking a complete staged file publishes it atomically without replacing
	// a destination that appeared after the initial existence check.
	return root.Link(staged, BackupFileName)
}
