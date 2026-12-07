package logic

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"sync"
	"time"
)

var (
	ErrServerPowerBusy        = errors.New("server power operation is in progress")
	ErrServerPowerUnsupported = errors.New("server power control is unavailable")
	ErrServerPowerTimeout     = errors.New("server power command timed out")
	ErrServerPowerFailed      = errors.New("server power command failed")
)

type serverPowerControl struct {
	operationMu   sync.Mutex
	run           func(context.Context, string, ...string) error
	probeTimeout  time.Duration
	actionTimeout time.Duration
}

var serverPower = serverPowerControl{
	run:           runServerCommand,
	probeTimeout:  3 * time.Second,
	actionTimeout: 45 * time.Second,
}

type serverPowerConfig struct {
	startCommand string
	stopCommand  string
	container    string
}

func serverContainerName() string {
	name := strings.TrimSpace(os.Getenv("L4D2_CONTAINER_NAME"))
	if name == "" {
		return "l4d2"
	}
	return name
}

func readServerPowerConfig() serverPowerConfig {
	return serverPowerConfig{
		startCommand: strings.TrimSpace(os.Getenv("L4D2_START_CMD")),
		stopCommand:  strings.TrimSpace(os.Getenv("L4D2_STOP_CMD")),
		container:    serverContainerName(),
	}
}

func ServerPowerSupported(ctx context.Context) bool {
	return serverPower.supported(ctx, readServerPowerConfig())
}

func (p *serverPowerControl) supported(ctx context.Context, config serverPowerConfig) bool {
	if config.startCommand != "" || config.stopCommand != "" {
		return config.startCommand != "" && config.stopCommand != ""
	}

	ctx, cancel := context.WithTimeout(ctx, p.probeTimeout)
	defer cancel()
	return p.run(ctx, "docker", "container", "inspect", "--", config.container) == nil
}

// WithServerPowerOperation serializes start, stop, and the existing restart operation.
func WithServerPowerOperation(run func() error) error {
	return serverPower.withOperation(run)
}

func (p *serverPowerControl) withOperation(run func() error) error {
	if !p.operationMu.TryLock() {
		return ErrServerPowerBusy
	}
	defer p.operationMu.Unlock()
	return run()
}

func StartServer(ctx context.Context) error {
	return serverPower.change(ctx, readServerPowerConfig(), "start")
}

func StopServer(ctx context.Context) error {
	return serverPower.change(ctx, readServerPowerConfig(), "stop")
}

func (p *serverPowerControl) change(ctx context.Context, config serverPowerConfig, action string) error {
	return p.withOperation(func() error {
		if !p.supported(ctx, config) {
			return ErrServerPowerUnsupported
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		// After dispatch, a client disconnect must not interrupt the operation
		// and free the lock for another action while the first one is running.
		ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), p.actionTimeout)
		defer cancel()
		var err error
		if config.startCommand == "" {
			err = p.run(ctx, "docker", action, "--", config.container)
		} else {
			command := config.startCommand
			if action == "stop" {
				command = config.stopCommand
			}
			err = runServerShellCommand(ctx, p.run, command)
		}
		if errors.Is(ctx.Err(), context.DeadlineExceeded) || errors.Is(err, context.DeadlineExceeded) {
			return ErrServerPowerTimeout
		}
		if err != nil {
			return ErrServerPowerFailed
		}
		return nil
	})
}

func RunServerRestartCommand() error {
	ctx := context.Background()
	if command := os.Getenv("L4D2_RESTART_CMD"); command != "" {
		return runServerShellCommand(ctx, runServerCommand, command)
	}
	return runServerCommand(ctx, "docker", "restart", "--", serverContainerName())
}

func runServerShellCommand(ctx context.Context, run func(context.Context, string, ...string) error, command string) error {
	if runtime.GOOS == "windows" {
		return run(ctx, "cmd.exe", "/c", command)
	}
	return run(ctx, "sh", "-c", command)
}

func runServerCommand(ctx context.Context, executable string, args ...string) error {
	return exec.CommandContext(ctx, executable, args...).Run()
}
