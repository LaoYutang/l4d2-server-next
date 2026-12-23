//go:build !windows && !linux

package logic

import (
	"errors"
	"os/exec"
)

func configurePluginDecoder(cmd *exec.Cmd) {}

func limitPluginDecoderMemory() error {
	return errors.New("此平台不支持受限插件解码")
}
