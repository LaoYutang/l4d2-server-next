package logic

import (
	"os/exec"

	"golang.org/x/sys/unix"
)

func configurePluginDecoder(cmd *exec.Cmd) {}

func limitPluginDecoderMemory() error {
	// RLIMIT_DATA covers private writable mappings on Linux >= 4.7, without
	// counting the large PROT_NONE address ranges reserved by the Go runtime.
	var limit unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_DATA, &limit); err != nil {
		return err
	}
	limit.Cur = min(limit.Cur, pluginDecoderMemory)
	limit.Max = limit.Cur
	return unix.Setrlimit(unix.RLIMIT_DATA, &limit)
}
