package logic

import (
	"bufio"
	"os"
	"strconv"
	"strings"
)

// Only read the aggregate line on the host. Do not disturb the existing
// gopsutil Percent(0) baseline, or count guest time twice.
type threadHostCPU struct {
	total, idle, steal uint64
}

func readThreadHostCPU() threadHostCPU {
	f, err := os.Open(threadProc + "/stat")
	if err != nil {
		return threadHostCPU{}
	}
	defer f.Close()
	line, err := bufio.NewReader(f).ReadString('\n')
	if err != nil {
		return threadHostCPU{}
	}
	return parseThreadHostCPU(line)
}

func parseThreadHostCPU(line string) threadHostCPU {
	fields := strings.Fields(line)
	if len(fields) < 9 || fields[0] != "cpu" {
		return threadHostCPU{}
	}
	var stat threadHostCPU
	for i, s := range fields[1:9] {
		n, err := strconv.ParseUint(s, 10, 64)
		if err != nil {
			return threadHostCPU{}
		}
		stat.total += n
		switch i {
		case 3, 4:
			stat.idle += n // idle and iowait
		case 7:
			stat.steal = n
		}
	}
	return stat
}

func (start threadHostCPU) percentTo(end threadHostCPU) (cpu, steal *float64) {
	if start.total == 0 || end.total <= start.total || end.idle < start.idle || end.steal < start.steal {
		return nil, nil
	}
	total, idle, stolen := end.total-start.total, end.idle-start.idle, end.steal-start.steal
	if idle > total || stolen > total-idle {
		return nil, nil
	}
	return threadValue(100 * float64(total-idle-stolen) / float64(total)), threadValue(100 * float64(stolen) / float64(total))
}
