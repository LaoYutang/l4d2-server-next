package logic

import (
	"errors"
	"fmt"
	"strings"
)

var (
	ErrInvalidPluginConfigExec     = errors.New("无效的插件配置执行请求")
	ErrPluginConfigExecUnavailable = errors.New("配置不存在或不属于已启用的插件")
	ErrPluginConfigExecRCON        = errors.New("RCON 执行失败")
	ErrPluginConfigExecRefused     = errors.New("游戏服务器拒绝执行配置文件")
)

// ExecPluginConfig asks the game server to execute the config already on disk.
func ExecPluginConfig(pluginName, configName, expectedRevision string) (string, error) {
	if err := validatePluginName(pluginName); err != nil {
		return "", ErrInvalidPluginConfigExec
	}
	if !executablePluginConfigName(configName) || expectedRevision == "" {
		return "", ErrInvalidPluginConfigExec
	}

	release, err := beginPluginMutation()
	if err != nil {
		return "", err
	}
	defer release()
	if _, err := checkPluginConfigForExec(pluginName, sourceModConfigDir+"/"+configName, expectedRevision); err != nil {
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

func executablePluginConfigName(configName string) bool {
	// Allow the selected preset's canonical subpath, never an absolute path,
	// an alias (including backslashes), or extra console arguments.
	clean, err := cleanPluginPath(configName)
	return err == nil && clean == configName && configName == strings.TrimSpace(configName) &&
		strings.HasSuffix(strings.ToLower(configName), ".cfg") && !strings.ContainsAny(configName, "\";")
}

// Both operations recheck the live deployment, exclusive ownership and the
// entire document. The editor lock is released before waiting for RCON.
func checkPluginConfigForExec(pluginName, p, expectedRevision string) (PluginTextConfig, error) {
	current, err := editPluginFile(pluginName, p, "", true, nil)
	if err != nil {
		return PluginTextConfig{}, ErrPluginConfigExecUnavailable
	}
	if current.Revision != expectedRevision {
		return PluginTextConfig{}, ErrPluginConfigConflict
	}
	return current, nil
}

// BeginPluginTempConfig validates the editor's existing sm_cvar command. The
// caller keeps the mutation reservation until the original RCON call returns.
func BeginPluginTempConfig(pluginName, p, cmd, expectedRevision string) (func(), error) {
	return PluginConfigManage.BeginTempConfig(pluginName, p, cmd, expectedRevision)
}

func (access PluginConfigAccess) BeginTempConfig(pluginName, p, cmd, expectedRevision string) (func(), error) {
	if validatePluginName(pluginName) != nil || p == "" || expectedRevision == "" {
		return nil, ErrInvalidPluginConfigExec
	}
	args, prefix := strings.CutPrefix(cmd, "sm_cvar ")
	key, quoted, found := strings.Cut(args, " ")
	// In the bundled basecommands.sp "protect" is a subcommand. Reject
	// arguments that SourceMod's char[64] / char[255] would truncate.
	if !prefix || !found || key == "" || strings.EqualFold(key, "protect") || len(key) >= 64 ||
		len(quoted) < 2 || quoted[0] != '"' || quoted[len(quoted)-1] != '"' ||
		len(quoted)-2 >= 255 || !safePluginConfigValue(quoted[1:len(quoted)-1]) {
		return nil, ErrInvalidPluginCvar
	}

	release, err := beginPluginMutation()
	if err != nil {
		return nil, err
	}
	cvars, err := access.tempConfigCvars(pluginName, p, expectedRevision)
	if err != nil {
		release()
		return nil, err
	}
	for _, item := range cvars {
		if item.Name == key {
			return release, nil
		}
	}
	release()
	return nil, ErrInvalidPluginCvar
}

func (access PluginConfigAccess) tempConfigCvars(name, p, revision string) ([]CvarConfig, error) {
	if access == PluginConfigManage {
		current, err := checkPluginConfigForExec(name, p, revision)
		if err != nil {
			return nil, err
		}
		return strictPluginCvars(current.Content), nil
	}
	// Reuse the guest editor's exact-path lookup under the mutation
	// reservation. A revision from the admin editor is not authorization.
	files, err := access.KeyValues(name, p)
	if err != nil {
		return nil, err
	}
	if len(files) != 1 || files[0].Path != p {
		return nil, ErrPluginConfigPath
	}
	if files[0].Revision != revision {
		return nil, ErrPluginConfigConflict
	}
	return files[0].Cvars, nil
}
