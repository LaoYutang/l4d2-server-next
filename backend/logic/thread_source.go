package logic

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const (
	threadProc   = "/host/proc"
	threadSocket = "/var/run/docker.sock"
	// Do not request Config.Env, command lines or other potentially sensitive fields.
	threadInspect = "{{.Id}}|{{.Name}}|{{.State.Running}}|{{.State.Pid}}|{{.State.StartedAt}}|{{.HostConfig.PidMode}}|{{.HostConfig.NanoCpus}}|{{.HostConfig.CpuQuota}}|{{.HostConfig.CpuPeriod}}"
)

var (
	errThreadContainer  = errors.New("无法确认本机游戏容器，请检查 Docker 权限和 L4D2_CONTAINER_NAME")
	errThreadIdentity   = errors.New("游戏进程或线程已退出或更换，请重新开始检测")
	errThreadPermission = errors.New("无法访问游戏线程，请检查 /host/proc 挂载和进程读取权限")
	errThreadSchedstat  = errors.New("游戏线程的 schedstat 不可用，仍可查看常规性能监控")
)

// ThreadMonitorPlatformSupported reports OS support only. Docker and procfs
// availability can change while the panel is running.
func ThreadMonitorPlatformSupported() bool {
	return runtime.GOOS == "linux"
}

func threadMonitorAvailable() (bool, string) {
	if _, _, err := threadMonitorConfig(); err != nil {
		return false, err.Error()
	}
	return true, ""
}

func threadMonitorConfig() (string, string, error) {
	if !ThreadMonitorPlatformSupported() {
		return "", "", errors.New("10ms 检测仅支持同机 Linux Docker 游戏服")
	}
	if _, err := os.Stat(threadProc + "/1/stat"); err != nil {
		return "", "", errors.New("无法读取宿主进程，请检查 /proc:/host/proc:ro 挂载及权限")
	}
	if info, err := os.Stat(threadSocket); err != nil || info.Mode()&os.ModeSocket == 0 {
		return "", "", errors.New("无法访问本机 Docker 套接字，无法确认游戏容器")
	}
	if _, err := exec.LookPath("docker"); err != nil {
		return "", "", errors.New("面板缺少 Docker 命令，无法确认游戏容器")
	}
	name := serverContainerName()
	port, err := threadGamePort(name, os.Getenv("L4D2_RCON_URL"))
	return name, port, err
}

// Only the local, paired Docker deployment is supported. A matching port on its
// own would also match remote RCON servers or another instance on this host.
func threadGamePort(name, address string) (string, error) {
	host, port, err := net.SplitHostPort(strings.TrimSpace(address))
	n, parseErr := strconv.ParseUint(port, 10, 16)
	if err != nil || parseErr != nil || n == 0 || !strings.EqualFold(name, host) {
		return "", errors.New("仅支持同机配套游戏容器，请核对 RCON 主机名、游戏端口和容器名")
	}
	return strconv.Itoa(int(n)), nil
}

func openThreadSource(ctx context.Context) (threadSource, ThreadTarget, error) {
	name, port, err := threadMonitorConfig()
	if err != nil {
		return nil, ThreadTarget{}, err
	}
	p := threadProbe{root: threadProc, docker: localThreadDocker, pause: func(ctx context.Context) error {
		select {
		case <-time.After(500 * time.Millisecond):
			return nil
		case <-ctx.Done():
			return errors.New("游戏线程预热已取消或超时")
		}
	}}
	ctx, cancel := context.WithTimeout(ctx, 7*time.Second)
	defer cancel()
	return p.open(ctx, name, port)
}

func localThreadDocker(ctx context.Context, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "docker", append([]string{"--host=unix://" + threadSocket, "container"}, args...)...)
	// A remote Docker context would make Docker PIDs unrelated to /host/proc.
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	return cmd.Output()
}

type threadProbe struct {
	root   string
	docker func(context.Context, ...string) ([]byte, error)
	pause  func(context.Context) error
}

func (p threadProbe) query(ctx context.Context, args ...string) ([]byte, error) {
	out, err := p.docker(ctx, args...)
	if ctx.Err() != nil {
		return nil, errors.New("本机 Docker 检查已取消或超时，请稍后重试")
	}
	if err != nil {
		return nil, errThreadContainer
	}
	return out, nil
}

type threadContainer struct {
	id, started, quota string
	init               int
}

func (p threadProbe) inspect(ctx context.Context, name string) (threadContainer, error) {
	out, err := p.query(ctx, "inspect", "--format", threadInspect, "--", name)
	if err != nil {
		return threadContainer{}, err
	}
	f := strings.Split(strings.TrimSpace(string(out)), "|")
	if len(f) != 9 || len(f[0]) != 64 || f[1] != "/"+name || f[4] == "" || f[5] != "" {
		return threadContainer{}, errThreadContainer
	}
	pid, err := strconv.Atoi(f[3])
	if err != nil || pid <= 0 || f[2] != "true" {
		return threadContainer{}, errors.New("游戏容器尚未运行，请启动后重试")
	}
	return threadContainer{id: f[0], init: pid, started: f[4], quota: threadCPUQuota(f[6], f[7], f[8])}, nil
}

func threadCPUQuota(nano, quota, period string) string {
	n, e1 := strconv.ParseInt(nano, 10, 64)
	q, e2 := strconv.ParseInt(quota, 10, 64)
	d, e3 := strconv.ParseInt(period, 10, 64)
	if e1 != nil || e2 != nil || e3 != nil {
		return "未知"
	}
	if n > 0 {
		return fmt.Sprintf("%.2f 核", float64(n)/1e9)
	}
	if q <= 0 {
		return "未配置"
	}
	if d <= 0 {
		d = 100000
	}
	return fmt.Sprintf("%.2f 核", float64(q)/float64(d))
}

func (p threadProbe) open(ctx context.Context, name, port string) (threadSource, ThreadTarget, error) {
	c, err := p.inspect(ctx, name)
	if err != nil {
		return nil, ThreadTarget{}, err
	}
	init, err := readThreadStat(p.root, c.init)
	if err != nil {
		return nil, ThreadTarget{}, err
	}
	game, tick, err := p.gameProcess(ctx, c, port)
	if err != nil {
		return nil, ThreadTarget{}, err
	}
	s := &procThreadSource{root: p.root, init: init, game: game}
	identity, err := s.warmup(ctx, p.pause)
	if err != nil {
		return nil, ThreadTarget{}, err
	}
	current, err := p.inspect(ctx, name)
	if err != nil {
		return nil, ThreadTarget{}, err
	}
	if c.id != current.id || c.init != current.init || c.started != current.started {
		return nil, ThreadTarget{}, errThreadIdentity
	}
	if err = s.bind(); err != nil {
		return nil, ThreadTarget{}, err
	}
	return s, ThreadTarget{PID: game.pid, TID: game.pid, TickRate: tick, Identity: identity, Quota: current.quota}, nil
}

// Use the container's host PID list, not the manager's PID namespace. PID 1
// is normally start.sh and srcds_run is another wrapper, neither is the game.
func (p threadProbe) gameProcess(ctx context.Context, c threadContainer, port string) (threadStat, int, error) {
	// Linux Docker appends ps -q for the container's PIDs. Supply only the
	// output columns, since -e conflicts with this process selection.
	out, err := p.query(ctx, "top", c.id, "-o", "pid,ppid,comm")
	if err != nil {
		return threadStat{}, 0, err
	}
	var candidates []int
	parents := make(map[int]int)
	for _, line := range strings.Split(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) < 3 {
			continue
		}
		pid, e := strconv.Atoi(f[0])
		parent, pe := strconv.Atoi(f[1])
		if e != nil || pe != nil || pid <= 0 {
			continue
		}
		parents[pid] = parent
		if f[2] == "srcds_linux" {
			candidates = append(candidates, pid)
		}
	}
	if _, ok := parents[c.init]; !ok {
		return threadStat{}, 0, errThreadContainer
	}
	var selected threadStat
	var tick int
	for _, pid := range candidates {
		// Check Docker's parent chain before opening any candidate's files.
		ancestor := pid
		for steps := 0; ancestor != c.init; steps++ {
			if steps >= len(parents) || parents[ancestor] <= 0 {
				return threadStat{}, 0, errThreadContainer
			}
			ancestor = parents[ancestor]
		}
		game, err := readThreadStat(p.root, pid)
		if err != nil {
			return threadStat{}, 0, err
		}
		if game.comm != "srcds_linux" || game.ppid != parents[pid] {
			return threadStat{}, 0, errThreadIdentity
		}
		raw, err := os.ReadFile(filepath.Join(p.root, strconv.Itoa(pid), "cmdline"))
		if err != nil {
			return threadStat{}, 0, threadFileError(err)
		}
		rate, ok := threadGameArgs(string(raw), port)
		if !ok {
			continue
		}
		if selected.pid != 0 {
			return threadStat{}, 0, errors.New("检测到多个匹配的游戏进程，无法唯一确定主线程")
		}
		selected, tick = game, rate
	}
	if selected.pid == 0 {
		return threadStat{}, 0, errors.New("未找到匹配当前实例端口的 srcds_linux 游戏进程")
	}
	return selected, tick, nil
}

func threadGameArgs(raw, port string) (int, bool) {
	args := strings.Split(strings.TrimSuffix(raw, "\x00"), "\x00")
	if len(args) == 0 || filepath.Base(args[0]) != "srcds_linux" {
		return 0, false
	}
	game, match, tick := false, false, 0
	for i := 1; i < len(args); i++ {
		if args[i] != "-game" && args[i] != "+hostport" && args[i] != "-port" && args[i] != "-tickrate" {
			continue
		}
		if i+1 >= len(args) {
			return 0, false
		}
		switch args[i] {
		case "-game":
			if args[i+1] != "left4dead2" {
				return 0, false
			}
			game = true
		case "+hostport", "-port":
			if args[i+1] != port {
				return 0, false
			}
			match = true
		case "-tickrate":
			n, err := strconv.ParseUint(args[i+1], 10, 16)
			if err == nil {
				tick = int(n)
			}
		}
		i++
	}
	return tick, game && match
}
