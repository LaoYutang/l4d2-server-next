package logic

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// stat's comm may contain spaces or ')' characters. After the final ')',
// state is field 3, ppid field 4 and starttime (since boot) field 22.
type threadStat struct {
	pid, ppid int
	comm      string
	started   uint64
}

func readThreadStat(root string, pid int) (threadStat, error) {
	data, err := os.ReadFile(filepath.Join(root, strconv.Itoa(pid), "stat"))
	if err != nil {
		return threadStat{}, threadFileError(err)
	}
	line := string(data)
	start, end := strings.IndexByte(line, '('), strings.LastIndexByte(line, ')')
	if start <= 0 || end <= start || strings.TrimSpace(line[:start]) != strconv.Itoa(pid) {
		return threadStat{}, errThreadIdentity
	}
	f := strings.Fields(line[end+1:])
	if len(f) < 20 || f[0] == "Z" || f[0] == "X" {
		return threadStat{}, errThreadIdentity
	}
	parent, pErr := strconv.Atoi(f[1])
	boot, sErr := strconv.ParseUint(f[19], 10, 64)
	if pErr != nil || sErr != nil {
		return threadStat{}, errThreadIdentity
	}
	return threadStat{pid: pid, ppid: parent, comm: line[start+1 : end], started: boot}, nil
}

func threadFileError(err error) error {
	if errors.Is(err, os.ErrPermission) {
		return errThreadPermission
	}
	return errThreadIdentity
}

type procThreadSource struct {
	root       string
	init, game threadStat
	fd         *os.File
	buf        [128]byte
}

func (s *procThreadSource) tasks() string {
	return filepath.Join(s.root, strconv.Itoa(s.game.pid), "task")
}

func (s *procThreadSource) Check() error {
	for _, prev := range []threadStat{s.init, s.game} {
		now, err := readThreadStat(s.root, prev.pid)
		if err != nil {
			return err
		}
		if now != prev {
			return errThreadIdentity
		}
	}
	// A task under /TGID/task/TID must belong to that thread group.
	// Only its original leader (TID == TGID) may be sampled.
	leader, err := readThreadStat(s.tasks(), s.game.pid)
	if err != nil {
		return err
	}
	if leader != s.game {
		return errThreadIdentity
	}
	return nil
}

// Bind once. Even if the numeric ID is reused, never open its replacement
// during sampling. Identity is checked again after opening to close the race.
func (s *procThreadSource) bind() error {
	tid := strconv.Itoa(s.game.pid)
	path := filepath.Join(s.tasks(), tid)
	raw, err := os.ReadFile(filepath.Join(path, "status"))
	if err != nil {
		return threadFileError(err)
	}
	var group string
	for line := range strings.Lines(string(raw)) {
		if val, ok := strings.CutPrefix(line, "Tgid:"); ok {
			group = strings.TrimSpace(val)
			break
		}
	}
	if group != tid {
		return errThreadIdentity
	}
	s.fd, err = os.Open(filepath.Join(path, "schedstat"))
	if err != nil {
		if errors.Is(err, os.ErrPermission) {
			return errThreadPermission
		}
		return errThreadSchedstat
	}
	if err = s.Check(); err == nil {
		_, err = s.Read()
	}
	if err != nil {
		_ = s.Close()
	}
	return err
}

func (s *procThreadSource) Close() error { return s.fd.Close() }

func (s *procThreadSource) Read() (threadCounters, error) {
	if _, err := s.fd.Seek(0, io.SeekStart); err != nil {
		return threadCounters{}, threadFileError(err)
	}
	n, err := s.fd.Read(s.buf[:])
	if err != nil {
		return threadCounters{}, threadFileError(err)
	}
	c, err := parseThreadCounters(s.buf[:n])
	if err != nil || c.Runtime == 0 {
		return threadCounters{}, errThreadSchedstat
	}
	return c, nil
}

func parseThreadCounters(line []byte) (threadCounters, error) {
	var values [3]uint64
	i := 0
	for field := range bytes.FieldsSeq(line) {
		if i == len(values) {
			return threadCounters{}, errThreadSchedstat
		}
		n, err := strconv.ParseUint(string(field), 10, 64)
		if err != nil {
			return threadCounters{}, errThreadSchedstat
		}
		values[i] = n
		i++
	}
	if i != 3 {
		return threadCounters{}, errThreadSchedstat
	}
	return threadCounters{Runtime: values[0], Wait: values[1], Slices: values[2]}, nil
}

// Preflight compares two half-second windows. A consistently dominant worker
// casts doubt on the main-thread assumption, but is never auto-selected.
func (s *procThreadSource) warmup(ctx context.Context, pause func(context.Context) error) (string, error) {
	before, err := s.runtimes(ctx)
	if err != nil {
		return "", err
	}
	var previous map[int]bool
	var active uint64
	for range 2 {
		if err = pause(ctx); err != nil {
			return "", err
		}
		after, err := s.runtimes(ctx)
		if err != nil {
			return "", err
		}
		if after[s.game.pid] < before[s.game.pid] {
			return "", errThreadIdentity
		}
		leader := after[s.game.pid] - before[s.game.pid]
		active += leader
		dominant := make(map[int]bool)
		for tid, now := range after {
			old, ok := before[tid]
			if !ok || now <= old || now-old <= leader+uint64(100*time.Millisecond) {
				continue
			}
			if previous[tid] {
				return "", errors.New("预热时其他线程持续明显更忙，无法确认游戏主线程，请稍后重试")
			}
			dominant[tid] = true
		}
		before, previous = after, dominant
	}
	if active < uint64(50*time.Millisecond) {
		return "游戏进程首线程（预热负载低，主线程候选）", nil
	}
	return "游戏进程首线程（已预热核验，主线程候选）", nil
}

func (s *procThreadSource) runtimes(ctx context.Context) (map[int]uint64, error) {
	if err := s.Check(); err != nil {
		return nil, err
	}
	dir := s.tasks()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, threadFileError(err)
	}
	totals := make(map[int]uint64, len(entries))
	for _, entry := range entries {
		if ctx.Err() != nil {
			return nil, errors.New("游戏线程预热已取消或超时")
		}
		tid, err := strconv.Atoi(entry.Name())
		if err != nil || tid <= 0 {
			continue
		}
		raw, err := os.ReadFile(filepath.Join(dir, entry.Name(), "schedstat"))
		if err != nil {
			// A short-lived worker may have exited since ReadDir.
			if tid != s.game.pid && errors.Is(err, os.ErrNotExist) {
				continue
			}
			if errors.Is(err, os.ErrPermission) {
				return nil, errThreadPermission
			}
			if check := s.Check(); check != nil {
				return nil, check
			}
			return nil, errThreadSchedstat
		}
		c, err := parseThreadCounters(raw)
		if err != nil {
			return nil, err
		}
		totals[tid] = c.Runtime
	}
	if totals[s.game.pid] == 0 {
		return nil, errThreadSchedstat
	}
	return totals, nil
}
