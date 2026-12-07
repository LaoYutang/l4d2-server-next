package logic

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"runtime"
	"testing"
	"time"
)

func TestServerPowerCapabilities(t *testing.T) {
	for _, test := range []struct {
		name          string
		start, stop   string
		probeErr      error
		wantProbe     bool
		wantSupported bool
	}{
		{name: "both custom commands", start: "configured start", stop: "configured stop", wantSupported: true},
		{name: "start only", start: "configured start"},
		{name: "stop only", stop: "configured stop"},
		{name: "stopped Docker container exists", wantProbe: true, wantSupported: true},
		{name: "Docker unavailable", probeErr: exec.ErrNotFound, wantProbe: true},
		{name: "container missing or inaccessible", probeErr: errors.New("inspect failed"), wantProbe: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			var ran bool
			control := serverPowerControl{
				probeTimeout: time.Second,
				run: func(ctx context.Context, executable string, args ...string) error {
					ran = true
					if _, bounded := ctx.Deadline(); !bounded {
						t.Error("Docker probe was not bounded")
					}
					want := []string{"container", "inspect", "--", "l4d2-preview"}
					if executable != "docker" || !reflect.DeepEqual(args, want) {
						t.Errorf("probe = %s %v, want docker %v", executable, args, want)
					}
					return test.probeErr
				},
			}
			config := serverPowerConfig{startCommand: test.start, stopCommand: test.stop, container: "l4d2-preview"}
			if got := control.supported(t.Context(), config); got != test.wantSupported || ran != test.wantProbe {
				t.Fatalf("supported = %v, probed = %v; want %v, %v", got, ran, test.wantSupported, test.wantProbe)
			}
		})
	}

	control := serverPowerControl{
		probeTimeout: 10 * time.Millisecond,
		run: func(ctx context.Context, _ string, _ ...string) error {
			<-ctx.Done()
			return ctx.Err()
		},
	}
	if control.supported(t.Context(), serverPowerConfig{container: "l4d2-preview"}) {
		t.Fatal("a timed-out Docker probe reported support")
	}
}

func TestServerPowerActionArguments(t *testing.T) {
	t.Setenv("L4D2_START_CMD", "")
	t.Setenv("L4D2_STOP_CMD", "")
	t.Setenv("L4D2_CONTAINER_NAME", " ")
	config := readServerPowerConfig()
	if config.container != "l4d2" {
		t.Fatalf("default container = %q", config.container)
	}

	t.Setenv("L4D2_CONTAINER_NAME", "  l4d2-preview  ")
	config = readServerPowerConfig()
	var calls [][]string
	control := serverPowerControl{
		probeTimeout: time.Second, actionTimeout: time.Second,
		run: func(ctx context.Context, executable string, args ...string) error {
			if _, bounded := ctx.Deadline(); !bounded {
				t.Error("unbounded power command")
			}
			calls = append(calls, append([]string{executable}, args...))
			return nil
		},
	}
	for _, action := range []string{"start", "stop"} {
		if err := control.change(t.Context(), config, action); err != nil {
			t.Fatal(err)
		}
	}
	wantDocker := [][]string{
		{"docker", "container", "inspect", "--", "l4d2-preview"},
		{"docker", "start", "--", "l4d2-preview"},
		{"docker", "container", "inspect", "--", "l4d2-preview"},
		{"docker", "stop", "--", "l4d2-preview"},
	}
	if !reflect.DeepEqual(calls, wantDocker) {
		t.Fatalf("Docker calls = %v, want %v", calls, wantDocker)
	}

	calls = nil
	t.Setenv("L4D2_START_CMD", "  configured start  ")
	t.Setenv("L4D2_STOP_CMD", "configured stop")
	config = readServerPowerConfig()
	for _, action := range []string{"start", "stop"} {
		if err := control.change(t.Context(), config, action); err != nil {
			t.Fatal(err)
		}
	}
	shell, flag := "sh", "-c"
	if runtime.GOOS == "windows" {
		shell, flag = "cmd.exe", "/c"
	}
	wantCustom := [][]string{{shell, flag, "configured start"}, {shell, flag, "configured stop"}}
	if !reflect.DeepEqual(calls, wantCustom) {
		t.Fatalf("custom calls = %v, want %v", calls, wantCustom)
	}
}

func TestServerPowerTimeoutAndFailureDoNotRetry(t *testing.T) {
	config := serverPowerConfig{startCommand: "test start", stopCommand: "test stop"}
	for _, timedOut := range []bool{true, false} {
		calls := 0
		control := serverPowerControl{
			probeTimeout: time.Second, actionTimeout: 15 * time.Millisecond,
			run: func(ctx context.Context, _ string, _ ...string) error {
				calls++
				if timedOut {
					<-ctx.Done()
					return ctx.Err()
				}
				return errors.New("private subprocess details")
			},
		}
		want := ErrServerPowerFailed
		if timedOut {
			want = ErrServerPowerTimeout
		}
		if err := control.change(t.Context(), config, "start"); !errors.Is(err, want) || calls != 1 {
			t.Fatalf("command result = %v, calls = %d; want %v and one call", err, calls, want)
		}
		if err := control.withOperation(func() error { return nil }); err != nil {
			t.Fatalf("lock was not released: %v", err)
		}
	}
}

func TestServerPowerMutualExclusionSurvivesDisconnect(t *testing.T) {
	config := serverPowerConfig{startCommand: "test start", stopCommand: "test stop"}
	started := make(chan context.Context, 1)
	complete := make(chan struct{})
	control := serverPowerControl{
		actionTimeout: 2 * time.Second,
		run: func(ctx context.Context, _ string, _ ...string) error {
			started <- ctx
			select {
			case <-complete:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		},
	}
	request, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { result <- control.change(request, config, "start") }()
	command := <-started
	cancel()
	if err := command.Err(); err != nil {
		t.Fatalf("client cancellation reached a dispatched command: %v", err)
	}
	if err := control.change(t.Context(), config, "stop"); !errors.Is(err, ErrServerPowerBusy) {
		t.Fatalf("parallel stop = %v, want busy", err)
	}
	if err := control.withOperation(func() error {
		t.Error("parallel restart was dispatched")
		return nil
	}); !errors.Is(err, ErrServerPowerBusy) {
		t.Fatalf("parallel restart = %v, want busy", err)
	}
	close(complete)
	if err := <-result; err != nil {
		t.Fatalf("start after disconnect: %v", err)
	}
}
