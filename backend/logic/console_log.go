package logic

import (
	"context"
	"errors"
	"os"
	"sync/atomic"

	"l4d2-manager-next/consts"
)

var ErrConsoleLogUnavailable = errors.New("游戏控制台日志不可用")

// A fast writer can regrow the file past a reader's old offset between polls.
// Notify every viewer of an in-place clear, even when the size never decreases.
var consoleLogGeneration atomic.Uint64

func ConsoleLogGeneration() uint64 {
	return consoleLogGeneration.Load()
}

// Empty and historical logs are readable even when the server is offline.
func OpenConsoleLog() (*os.File, error) {
	file, err := openConsoleFile(consts.GamePath, false)
	if err != nil {
		return nil, ErrConsoleLogUnavailable
	}
	return file, nil
}

// An existing handle can outlive removal or a change in read permissions.
func ConsoleLogReadable(file *os.File) bool {
	current, err := OpenConsoleLog()
	if err != nil {
		return false
	}
	defer current.Close()
	return sameLogFile(file, current)
}

func sameLogFile(a, b *os.File) bool {
	first, err := a.Stat()
	if err != nil {
		return false
	}
	second, err := b.Stat()
	return err == nil && os.SameFile(first, second)
}

func ClearConsoleLog(ctx context.Context) error {
	file, err := OpenConsoleLog()
	if err != nil {
		return err
	}
	defer file.Close()
	writer, err := openConsoleFile(consts.GamePath, true)
	if err != nil {
		return err
	}
	defer writer.Close()
	if !sameLogFile(file, writer) || !sameConsoleFile(consts.GamePath, writer) || ctx.Err() != nil {
		return ErrConsoleLogUnavailable
	}
	if err := writer.Truncate(0); err != nil {
		return err
	}
	consoleLogGeneration.Add(1)
	return nil
}
