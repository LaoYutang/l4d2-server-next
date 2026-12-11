package logic

import (
	"fmt"
	"l4d2-manager-next/consts"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strings"
)

const sourceModConfigDir = "cfg/sourcemod"

type pluginConfigPathPair struct {
	PluginDir string
	ConfigDir string
}

func pluginConfigPathPairs(pluginName string) []pluginConfigPathPair {
	storePath := getStorePath()
	return []pluginConfigPathPair{
		{
			PluginDir: filepath.Join(storePath, pluginName, "left4dead2", "addons", "sourcemod", "plugins"),
			ConfigDir: filepath.Join(storePath, pluginName, "left4dead2", "cfg", "sourcemod"),
		},
		{
			PluginDir: filepath.Join(storePath, pluginName, "addons", "sourcemod", "plugins"),
			ConfigDir: filepath.Join(storePath, pluginName, "cfg", "sourcemod"),
		},
	}
}

func getPluginConfigCandidates(pluginName string) map[string]bool {
	candidateConfigs := make(map[string]bool)

	for _, paths := range pluginConfigPathPairs(pluginName) {
		if entries, err := os.ReadDir(paths.PluginDir); err == nil {
			for _, entry := range entries {
				if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".smx") {
					baseName := strings.TrimSuffix(entry.Name(), ".smx")
					for _, file := range sourceModConfigNames(baseName) {
						candidateConfigs[file] = true
					}
				}
			}
		}

		if entries, err := os.ReadDir(paths.ConfigDir); err == nil {
			for _, entry := range entries {
				if !entry.IsDir() && strings.HasSuffix(entry.Name(), ".cfg") {
					candidateConfigs[entry.Name()] = true
				}
			}
		}
	}

	return candidateConfigs
}

func sourceModConfigNames(smxBase string) []string {
	names := []string{smxBase + ".cfg"}
	switch {
	case strings.HasPrefix(smxBase, "l4d2_"):
		return append(names, "l4d_"+strings.TrimPrefix(smxBase, "l4d2_")+".cfg")
	case strings.HasPrefix(smxBase, "l4d_"):
		return append(names, "l4d2_"+strings.TrimPrefix(smxBase, "l4d_")+".cfg")
	default:
		return names
	}
}

type pluginConfigFileClaim struct {
	bundled bool
	smx     []string
}

func deployedPluginConfigClaims(record PluginConfig) map[string]pluginConfigFileClaim {
	result := make(map[string]pluginConfigFileClaim)
	for _, file := range slices.Concat(record.Files, record.ConfigFiles) {
		clean, err := cleanPluginPath(file)
		if err != nil {
			continue
		}
		switch {
		case strings.EqualFold(path.Dir(clean), sourceModConfigDir) && strings.EqualFold(path.Ext(clean), ".cfg"):
			name := path.Base(clean)
			claim := result[name]
			claim.bundled = true
			result[name] = claim
		case strings.EqualFold(path.Dir(clean), SMXPluginRelDir) && strings.EqualFold(path.Ext(clean), ".smx"):
			base := strings.TrimSuffix(path.Base(clean), path.Ext(clean))
			for _, name := range sourceModConfigNames(base) {
				claim := result[name]
				claim.smx = append(claim.smx, clean)
				result[name] = claim
			}
		}
	}
	return result
}

func readServerPluginConfigCvars(cfgName string) []CvarConfig {
	serverCfgPath := filepath.Join(consts.GamePath, "cfg", "sourcemod", cfgName)
	if _, errStat := os.Stat(serverCfgPath); errStat != nil {
		return nil
	}

	cvars, err := ParseSourceModConfig(serverCfgPath)
	if err != nil {
		fmt.Printf("Failed to parse server config %s: %v\n", serverCfgPath, err)
		return nil
	}
	return cvars
}

func pluginHasConfig(pluginName string) bool {
	for cfgName := range getPluginConfigCandidates(pluginName) {
		if len(readServerPluginConfigCvars(cfgName)) > 0 {
			return true
		}
	}
	return false
}

func GetPluginConfigs(pluginName string) ([]PluginConfigFile, error) {
	configs := make([]PluginConfigFile, 0, 2)
	candidateConfigs := getPluginConfigCandidates(pluginName)

	for cfgName := range candidateConfigs {
		if cvars := readServerPluginConfigCvars(cfgName); len(cvars) > 0 {
			configs = append(configs, PluginConfigFile{
				FileName: cfgName,
				Cvars:    cvars,
			})
		}
	}

	return configs, nil
}

func SavePluginConfig(configName string, updates map[string]string) error {
	defer acquirePluginOperation()()
	// Security check: configName should be just a filename, no paths
	if strings.Contains(configName, "/") || strings.Contains(configName, "\\") {
		return fmt.Errorf("invalid config name")
	}

	cfgPath := filepath.Join(consts.GamePath, "cfg", "sourcemod", configName)
	if _, err := os.Stat(cfgPath); os.IsNotExist(err) {
		return fmt.Errorf("config file not found")
	}

	return UpdateSourceModConfig(cfgPath, updates)
}
