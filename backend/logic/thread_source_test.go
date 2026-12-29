package logic

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

// Entirely synthetic fixtures; tests never connect to Docker, /proc or RCON.
const (
	probeGameArgs = "./srcds_linux\x00-game\x00left4dead2\x00-tickrate\x00100\x00+hostport\x0027015\x00"
	probeTop      = "PID PPID COMMAND\n410 1 start.sh\n420 410 srcds_run\n430 420 srcds_linux\n"
)

func probeStat(pid int, comm string, parent, start int) string {
	return fmt.Sprintf("%d (%s) S %d%s %d 0 0\n", pid, comm, parent, strings.Repeat(" 0", 17), start)
}

func probeFile(t *testing.T, root, path, content string) {
	t.Helper()
	full := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(full, []byte(content), 0600); err != nil {
		t.Fatal(err)
	}
}

func newTestThreadProbe(t *testing.T, top string) threadProbe {
	t.Helper()
	root := t.TempDir()
	for path, value := range map[string]string{
		"410/stat":               probeStat(410, "start (me) now", 1, 3),
		"430/stat":               probeStat(430, "srcds_linux", 420, 11),
		"430/cmdline":            probeGameArgs,
		"430/task/430/stat":      probeStat(430, "srcds_linux", 420, 11),
		"430/task/430/status":    "Name:\tsrcds_linux\nTgid:\t430\nPid:\t430\n",
		"430/task/430/schedstat": "123 100 42\n",
		"430/task/431/schedstat": "80000000 0 2\n",
		// Unrelated service with identical arguments, absent from docker top.
		"440/stat":    probeStat(440, "srcds_linux", 420, 12),
		"440/cmdline": probeGameArgs,
	} {
		probeFile(t, root, path, value)
	}
	id := strings.Repeat("a", 64)
	return threadProbe{
		root:  root,
		pause: func(context.Context) error { return nil },
		docker: func(ctx context.Context, args ...string) ([]byte, error) {
			switch {
			case slices.Equal(args, []string{"inspect", "--format", threadInspect, "--", "l4d2"}):
				return []byte(id + "|/l4d2|true|410|started||1500000000|0|0\n"), nil
			case slices.Equal(args, []string{"top", id, "-o", "pid,ppid,comm"}):
				return []byte(top), nil
			default:
				t.Fatalf("unexpected command: %v", args)
				return nil, nil
			}
		},
	}
}

func TestThreadSourceContainerAndCounters(t *testing.T) {
	p := newTestThreadProbe(t, probeTop)
	var elapsed int
	p.pause = func(context.Context) error {
		elapsed += 200000000
		probeFile(t, p.root, "430/task/430/schedstat", fmt.Sprintf("%d 133 70", elapsed))
		return nil
	}
	s, target, err := p.open(t.Context(), "l4d2", "27015")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if target.PID != 430 || target.TID != 430 || target.TickRate != 100 || target.Quota != "1.50 核" || !strings.Contains(target.Identity, "已预热") {
		t.Fatalf("target %+v", target)
	}
	probeFile(t, p.root, "430/task/430/schedstat", "400000050 200 85\n")
	got, err := s.Read()
	if err != nil || got != (threadCounters{Runtime: 400000050, Wait: 200, Slices: 85}) {
		t.Fatalf("read %+v %v", got, err)
	}
	if err := s.Check(); err != nil {
		t.Fatal(err)
	}
	probeFile(t, p.root, "430/task/430/stat", probeStat(430, "srcds_linux", 420, 12))
	if !errors.Is(s.Check(), errThreadIdentity) {
		t.Fatal("accepted reused TID")
	}
}

func TestThreadSourceIdleAndExit(t *testing.T) {
	p := newTestThreadProbe(t, probeTop)
	s, target, err := p.open(t.Context(), "l4d2", "27015")
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if !strings.Contains(target.Identity, "负载低") || target.TID != 430 {
		t.Fatalf("%+v", target)
	}
	if err := os.Remove(filepath.Join(p.root, "430/stat")); err != nil {
		t.Fatal(err)
	}
	if !errors.Is(s.Check(), errThreadIdentity) {
		t.Fatal("missed game exit")
	}
}

func TestThreadSourceRejectsWrongTarget(t *testing.T) {
	for _, tc := range []struct{ name, top, file, data, want string }{
		{"wrapper", strings.Replace(probeTop, "srcds_linux", "srcds_run", 1), "", "", "未找到"},
		{"other container", strings.Replace(probeTop, "420 410", "420 111", 1), "", "", "容器"},
		{"ambiguous", probeTop + "440 420 srcds_linux\n", "", "", "多个"},
		{"port", probeTop, "430/cmdline", strings.Replace(probeGameArgs, "27015", "27016", 1), "未找到"},
		{"conflicting port", probeTop, "430/cmdline", probeGameArgs + "-port\x0027016\x00", "未找到"},
		{"other game", probeTop, "430/cmdline", strings.Replace(probeGameArgs, "left4dead2", "other", 1), "未找到"},
		{"wrong tgid", probeTop, "430/task/430/status", "Tgid: 431\n", "更换"},
		{"zombie", probeTop, "430/stat", strings.Replace(probeStat(430, "srcds_linux", 420, 11), ") S", ") Z", 1), "退出"},
		{"disabled", probeTop, "430/task/430/schedstat", "0 0 0", "schedstat"},
		{"malformed", probeTop, "430/task/430/schedstat", "123 -1 3", "schedstat"},
		{"missing", probeTop, "430/task/430/schedstat", "", "schedstat"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := newTestThreadProbe(t, tc.top)
			if tc.file != "" {
				if tc.data == "" {
					if err := os.Remove(filepath.Join(p.root, tc.file)); err != nil {
						t.Fatal(err)
					}
				} else {
					probeFile(t, p.root, tc.file, tc.data)
				}
			}
			s, _, err := p.open(t.Context(), "l4d2", "27015")
			if s != nil {
				_ = s.Close()
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
}

func TestThreadSourceWorkerAndReplacement(t *testing.T) {
	for _, kind := range []string{"worker", "container", "init", "process"} {
		t.Run(kind, func(t *testing.T) {
			p := newTestThreadProbe(t, probeTop)
			var elapsed int
			p.pause = func(context.Context) error {
				elapsed += 400000000
				switch kind {
				case "worker":
					probeFile(t, p.root, "430/task/431/schedstat", fmt.Sprintf("%d 4 2", elapsed))
				case "init":
					probeFile(t, p.root, "410/stat", probeStat(410, "start (me) now", 1, 4))
				case "process":
					probeFile(t, p.root, "430/stat", probeStat(430, "srcds_linux", 420, 13))
				}
				return nil
			}
			original := p.docker
			p.docker = func(ctx context.Context, args ...string) ([]byte, error) {
				out, err := original(ctx, args...)
				if elapsed > 0 && kind == "container" {
					out = []byte(strings.Replace(string(out), "started", "restart", 1))
				}
				return out, err
			}
			s, _, err := p.open(t.Context(), "l4d2", "27015")
			if s != nil {
				_ = s.Close()
			}
			if kind == "worker" {
				if err == nil || !strings.Contains(err.Error(), "其他线程") {
					t.Fatalf("worker %v", err)
				}
			} else if !errors.Is(err, errThreadIdentity) {
				t.Fatalf("change %v", err)
			}
		})
	}
}

func TestThreadSourceConfigAndErrors(t *testing.T) {
	if port, err := threadGamePort("l4d2", "l4d2:27015"); err != nil || port != "27015" {
		t.Fatalf("port %s %v", port, err)
	}
	for _, bad := range []string{"remote:27015", "l4d2:0", "l4d2:65536", "l4d2"} {
		if _, err := threadGamePort("l4d2", bad); err == nil {
			t.Fatalf("accepted %q", bad)
		}
	}
	if threadCPUQuota("0", "75000", "100000") != "0.75 核" || threadCPUQuota("0", "0", "0") != "未配置" {
		t.Fatal("quota")
	}
	p := newTestThreadProbe(t, probeTop)
	p.docker = func(context.Context, ...string) ([]byte, error) { return nil, errors.New("sensitive data") }
	_, _, err := p.open(t.Context(), "l4d2", "27015")
	if !errors.Is(err, errThreadContainer) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, _, err := p.open(ctx, "l4d2", "27015"); err == nil || !strings.Contains(err.Error(), "取消") {
		t.Fatalf("cancel %v", err)
	}
	if !errors.Is(threadFileError(os.ErrPermission), errThreadPermission) {
		t.Fatal("wrong permission error")
	}
}

func BenchmarkThreadSchedstatRead(b *testing.B) {
	path := filepath.Join(b.TempDir(), "schedstat")
	if err := os.WriteFile(path, []byte("14568422114 803322 43298\n"), 0600); err != nil {
		b.Fatal(err)
	}
	f, err := os.Open(path)
	if err != nil {
		b.Fatal(err)
	}
	defer f.Close()
	s := procThreadSource{fd: f}
	b.ReportAllocs()
	for b.Loop() {
		if _, err := s.Read(); err != nil {
			b.Fatal(err)
		}
	}
}

func TestThreadSourceRejectsUnpairedContainer(t *testing.T) {
	p := newTestThreadProbe(t, probeTop)
	original := p.docker
	for _, replacement := range []string{"|/other|true|410|started||", "|/l4d2|true|410|started|host|", "|/l4d2|true|410|started|container:other|", "|/l4d2|false|0|started||"} {
		p.docker = func(ctx context.Context, args ...string) ([]byte, error) {
			out, err := original(ctx, args...)
			return []byte(strings.Replace(string(out), "|/l4d2|true|410|started||", replacement, 1)), err
		}
		if _, err := p.inspect(t.Context(), "l4d2"); err == nil {
			t.Fatalf("accepted %q", replacement)
		}
	}
}
