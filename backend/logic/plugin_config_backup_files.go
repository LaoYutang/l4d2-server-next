package logic

import (
	"errors"
	"fmt"
	"l4d2-manager-next/consts"
	"math"
	"os"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"golang.org/x/text/encoding/simplifiedchinese"
)

type pluginConfigBackupTarget struct {
	ref    PluginConfigBackupTargetRef
	status string
	reason string
	files  map[string]pluginConfigFileClaim
	scope  *pluginConfigScope
}

func pluginConfigBackupTargetFor(name string) (pluginConfigBackupTarget, error) {
	if err := validatePluginName(name); err != nil {
		return pluginConfigBackupTarget{}, ErrInvalidPluginConfigBackup
	}
	state, err := readPluginState()
	if err != nil {
		return pluginConfigBackupTarget{}, err
	}
	for _, record := range state.Enabled {
		if record.Name == name {
			return enabledPluginConfigBackupTarget(state, record, deployedPluginConfigClaims(record))
		}
	}
	return pluginConfigBackupTarget{status: "missing", reason: "请先启用插件"}, nil
}

func enabledPluginConfigBackupTarget(state *pluginState, record PluginConfig, files map[string]pluginConfigFileClaim) (pluginConfigBackupTarget, error) {
	scope, err := pluginConfigScopeFor(state, record.Name)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, ErrPluginConfigUnavailable) {
		return pluginConfigBackupTarget{status: "missing", reason: "插件库中没有此插件"}, nil
	}
	if err != nil {
		return pluginConfigBackupTarget{}, err
	}
	if scope.kind != "sm" && scope.kind != "mix" {
		return pluginConfigBackupTarget{status: "incompatible", reason: "目标插件不支持 CVAR 配置"}, nil
	}
	deploymentID := record.DeploymentID
	if deploymentID == "" {
		// Use the same legacy ID before and after package metadata initialization.
		deploymentID = "legacy-" + uuid.NewSHA1(uuid.NameSpaceOID, []byte(record.Name)).String()
	}
	return pluginConfigBackupTarget{
		ref:   PluginConfigBackupTargetRef{PluginName: record.Name, DeploymentID: deploymentID},
		files: files, scope: scope,
	}, nil
}

func (target pluginConfigBackupTarget) eligibility(file string) (status, reason string) {
	_, claimed := target.files[file]
	switch {
	case target.status != "":
		return target.status, target.reason
	case !claimed || !target.scope.owns(sourceModConfigDir+"/"+file):
		return "missing", "目标插件没有同名配置文件"
	case len(target.scope.sharedBy(sourceModConfigDir+"/"+file)) != 0:
		return "incompatible", "此配置文件也归属于其他已启用插件"
	default:
		return "", ""
	}
}

// SourceMod can leave generated cfg files behind when the old SMX is removed.
// A generated file older than its deployed SMX cannot confirm a matching schema.
func (claim pluginConfigFileClaim) currentForApply(game *os.Root, configPath string) bool {
	if claim.bundled {
		return true
	}
	cfg, err := game.Stat(configPath)
	if err != nil {
		return false
	}
	known := false
	for _, source := range claim.smx {
		if err := checkPluginFile(game, source, false); err != nil {
			continue
		}
		smx, err := game.Stat(source)
		if err != nil {
			continue
		}
		if cfg.ModTime().Before(smx.ModTime()) {
			return false
		}
		known = true
	}
	return known
}

func backupCvarsByName(content string) map[string]pluginConfigAssignment {
	cvars := make(map[string]pluginConfigAssignment)
	for _, cvar := range parseStrictPluginCvars(content) {
		cvars[strings.ToLower(cvar.name)] = cvar
	}
	return cvars
}

func listPluginConfigBackupCandidates(target pluginConfigBackupTarget) ([]PluginConfigBackupCandidate, error) {
	if target.status != "" {
		return nil, fmt.Errorf("%w：%s", ErrInvalidPluginConfigBackup, target.reason)
	}
	game, err := os.OpenRoot(consts.GamePath)
	if err != nil {
		return nil, err
	}
	defer game.Close()
	source, err := openPluginRoot(target.ref.PluginName)
	if err != nil {
		return nil, err
	}
	defer source.Close()
	candidates := make([]PluginConfigBackupCandidate, 0)
	for file := range target.files {
		if status, _ := target.eligibility(file); status != "" {
			continue
		}
		configPath := path.Join(sourceModConfigDir, file)
		if !target.scope.available(game, configPath) {
			continue
		}
		current, _, err := readPluginTextFile(game, configPath)
		if err != nil {
			continue
		}
		var bundled map[string]pluginConfigAssignment
		if original, _, err := readPluginTextFile(source, configPath); err == nil {
			bundled = backupCvarsByName(original.Content)
		}
		for _, cvar := range parseStrictPluginCvars(current.Content) {
			baseline := cvar.baseline
			if original, ok := bundled[strings.ToLower(cvar.name)]; ok {
				baseline = &original.value
			}
			candidates = append(candidates, PluginConfigBackupCandidate{
				PluginConfigBackupItemKey: PluginConfigBackupItemKey{FileName: file, Name: cvar.name},
				Value:                     cvar.value, BaselineValue: baseline, Changed: baseline != nil && *baseline != cvar.value,
				Description: cvar.description,
			})
		}
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].FileName == candidates[j].FileName {
			return candidates[i].Name < candidates[j].Name
		}
		return candidates[i].FileName < candidates[j].FileName
	})
	return candidates, nil
}

func planPluginConfigBackupFile(game *os.Root, target pluginConfigBackupTarget, file string, indices []int, items []PluginConfigBackupPreviewItem) (*pluginConfigBackupWrite, string) {
	status, reason := target.eligibility(file)
	if status != "" {
		for _, index := range indices {
			items[index].Status, items[index].Reason = status, reason
		}
		return nil, ""
	}
	configPath := path.Join(sourceModConfigDir, file)
	config, mode, err := readPluginTextFile(game, configPath)
	if err != nil {
		status, reason = "incompatible", "目标配置无法安全读取"
		if errors.Is(err, os.ErrNotExist) {
			status, reason = "missing", "目标配置尚未部署或生成"
		}
		for _, index := range indices {
			items[index].Status, items[index].Reason = status, reason
		}
		return nil, ""
	}
	if !target.scope.available(game, configPath) || !target.files[file].currentForApply(game, configPath) {
		for _, index := range indices {
			items[index].Status, items[index].Reason = "missing", "等待当前版本生成或更新配置文件"
		}
		return nil, config.Revision
	}
	cvars := backupCvarsByName(config.Content)
	updates := make(map[string]string, len(indices))
	readyIndices := make([]int, 0, len(indices))
	for _, index := range indices {
		item := &items[index]
		cvar, found := cvars[strings.ToLower(item.Name)]
		switch {
		case len(cvars) == 0:
			item.Status, item.Reason = "incompatible", "目标文件不是标准键值 CFG"
		case !found || cvar.name != item.Name:
			item.Status, item.Reason = "missing", "目标文件中没有同名配置项"
		default:
			item.CurrentValue = &cvar.value
			switch {
			case cvar.value == item.Value:
				item.Status = "same"
			case !safePluginConfigValue(item.Value):
				item.Status, item.Reason = "incompatible", "备份值包含无法安全写入的字符"
			case !withinPluginConfigBackupBounds(item.Value, cvar.min, cvar.max):
				item.Status, item.Reason = "incompatible", "备份值不满足目标配置的取值范围"
			default:
				if config.Encoding == "gbk" {
					if _, err := simplifiedchinese.GBK.NewEncoder().String(item.Value); err != nil {
						item.Status, item.Reason = "incompatible", "目标文件的 GBK 编码无法表示备份值"
						continue
					}
				}
				item.Status = "ready"
				updates[item.Name] = item.Value
				readyIndices = append(readyIndices, index)
			}
		}
	}
	if len(updates) == 0 {
		return nil, config.Revision
	}
	encoded, err := renderPluginConfigFile(config, updates)
	if err != nil {
		for _, index := range readyIndices {
			items[index].Status, items[index].Reason = "incompatible", "应用后目标配置超出可编辑大小或编码范围"
		}
		return nil, config.Revision
	}
	return &pluginConfigBackupWrite{path: configPath, mode: mode, revision: config.Revision, content: encoded}, config.Revision
}

func withinPluginConfigBackupBounds(value string, min, max *string) bool {
	if min == nil && max == nil {
		return true
	}
	number, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
		return false
	}
	if min != nil {
		lower, err := strconv.ParseFloat(*min, 64)
		if err != nil || !(number >= lower) {
			return false
		}
	}
	if max != nil {
		upper, err := strconv.ParseFloat(*max, 64)
		if err != nil || !(number <= upper) {
			return false
		}
	}
	return true
}
