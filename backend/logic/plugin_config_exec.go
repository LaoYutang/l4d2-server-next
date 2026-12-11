package logic

import (
	"errors"
	"fmt"
	"l4d2-manager-next/consts"
	"os"
	"path"
	"strings"
)

var (
	ErrInvalidPluginConfigExec     = errors.New("无效的插件配置执行请求")
	ErrPluginConfigExecUnavailable = errors.New("配置不存在或不属于已启用的插件")
	ErrPluginConfigExecRCON        = errors.New("RCON 执行失败")
	ErrPluginConfigExecRefused     = errors.New("游戏服务器拒绝执行配置文件")
)

// ExecPluginConfig asks the game server to execute the config already on disk.
func ExecPluginConfig(pluginName, configName string) (string, error) {
	if err := validatePluginName(pluginName); err != nil {
		return "", ErrInvalidPluginConfigExec
	}
	if _, err := cleanPluginPath(configName); err != nil || configName != strings.TrimSpace(configName) ||
		!strings.HasSuffix(configName, ".cfg") || strings.ContainsAny(configName, "/\\\";") {
		return "", ErrInvalidPluginConfigExec
	}

	release, err := beginPluginMutation()
	if err != nil {
		return "", err
	}
	defer release()
	if err := checkPluginConfigForExec(pluginName, configName); err != nil {
		return "", err
	}

	output, err := executePluginRconCommand("exec " + quoteSourceModArg("sourcemod/"+configName))
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrPluginConfigExecRCON, err)
	}
	for _, line := range strings.Split(output, "\n") {
		line = strings.ToLower(strings.TrimSpace(line))
		line = strings.TrimPrefix(line, "exec: ")
		if strings.HasPrefix(line, "couldn't exec ") || strings.HasPrefix(line, "could not exec ") ||
			line == "unknown command \"exec\"" || line == "unknown command exec" {
			return "", ErrPluginConfigExecRefused
		}
	}
	return output, nil
}

func checkPluginConfigForExec(pluginName, configName string) error {
	defer acquirePluginOperation()()
	state, err := readPluginState()
	if err != nil {
		return err
	}
	for _, record := range state.Enabled {
		if record.Name != pluginName {
			continue
		}
		if _, owned := deployedPluginConfigClaims(record)[configName]; !owned || !getPluginConfigCandidates(pluginName)[configName] {
			return ErrPluginConfigExecUnavailable
		}
		game, err := os.OpenRoot(consts.GamePath)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return ErrPluginConfigExecUnavailable
			}
			return err
		}
		defer game.Close()
		cfgPath := path.Join(sourceModConfigDir, configName)
		if err := checkPluginFile(game, cfgPath, false); err != nil {
			return ErrPluginConfigExecUnavailable
		}
		file, err := game.Open(cfgPath)
		if err != nil {
			return ErrPluginConfigExecUnavailable
		}
		return file.Close()
	}
	return ErrPluginConfigExecUnavailable
}
