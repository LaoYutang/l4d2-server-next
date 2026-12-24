package logic

import (
	"context"
	"errors"
	"io"
	"os"
	"regexp"
	"strings"
	"sync/atomic"
	"time"

	"l4d2-manager-next/consts"
	"l4d2-manager-next/pkg/rcon"
)

var ErrConsoleLogUnavailable = errors.New("游戏控制台日志不可用")

// A fast writer can regrow the file past a reader's old offset between polls.
// Notify every viewer of an in-place clear, even when the size never decreases.
var consoleLogGeneration atomic.Uint64

func ConsoleLogGeneration() uint64 {
	return consoleLogGeneration.Load()
}

var consoleSessionPattern = regexp.MustCompile(`^[0-9a-fA-F]{16}$`)

// The optional SourceMod plugin stores a per-launch ID on the shared volume.
// Require a matching live reply. A stale file or RCON pointed at another
// instance must not make this instance's log available.
func consolePluginEnabled(ctx context.Context, gamePath string) bool {
	address, password := os.Getenv("L4D2_RCON_URL"), os.Getenv("L4D2_RCON_PASSWORD")
	if address == "" || password == "" {
		return false
	}
	file, err := openConsoleMarker(gamePath)
	if err != nil {
		return false
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, 21))
	id := strings.TrimSpace(string(data))
	if err != nil || len(data) > 20 || !consoleSessionPattern.MatchString(id) {
		return false
	}
	reply, err := rcon.ExecuteContext(ctx, address, password, "l4d2_manager_condebug")
	return err == nil && strings.TrimSpace(reply) == "condebug "+id
}

func ConsoleLogActive(ctx context.Context, file *os.File) bool {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	enabled, known := consoleProcessEnabled(ctx, consts.GamePath)
	if !known && ctx.Err() == nil {
		enabled = consolePluginEnabled(ctx, consts.GamePath)
	}
	return enabled && ctx.Err() == nil && sameConsoleFile(consts.GamePath, file)
}

func OpenConsoleLog(ctx context.Context) (*os.File, error) {
	file, err := openConsoleFile(consts.GamePath, false)
	if err != nil {
		return nil, ErrConsoleLogUnavailable
	}
	if !ConsoleLogActive(ctx, file) {
		file.Close()
		return nil, ErrConsoleLogUnavailable
	}
	return file, nil
}

func ClearConsoleLog(ctx context.Context) error {
	file, err := OpenConsoleLog(ctx)
	if err != nil {
		return err
	}
	defer file.Close()
	writer, err := openConsoleFile(consts.GamePath, true)
	if err != nil {
		return err
	}
	defer writer.Close()
	original, err := file.Stat()
	if err != nil {
		return err
	}
	target, err := writer.Stat()
	if err != nil || !os.SameFile(original, target) || !sameConsoleFile(consts.GamePath, writer) || ctx.Err() != nil {
		return ErrConsoleLogUnavailable
	}
	if err := writer.Truncate(0); err != nil {
		return err
	}
	consoleLogGeneration.Add(1)
	return nil
}
