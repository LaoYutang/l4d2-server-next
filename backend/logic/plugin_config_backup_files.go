package logic

import (
	"errors"
	"fmt"
	"l4d2-manager-next/consts"
	"math"
	"os"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"golang.org/x/text/encoding/simplifiedchinese"
)

type pluginConfigBackupTarget struct {
	ref    PluginConfigBackupTargetRef
	status string
	reason string
	files  map[string]pluginConfigFileClaim
	shared map[string]bool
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
	metadata := state.metadata(record.Name)
	if metadata == nil {
		// Older deployment records may precede metadata initialization.
		scanned, _, err := scanPlugin(record.Name)
		if errors.Is(err, os.ErrNotExist) {
			return pluginConfigBackupTarget{status: "missing", reason: "插件库中没有此插件"}, nil
		}
		if err != nil {
			return pluginConfigBackupTarget{}, err
		}
		metadata = &scanned
	}
	if metadata.Type != "sm" && metadata.Type != "mix" {
		return pluginConfigBackupTarget{status: "incompatible", reason: "目标插件不支持 CVAR 配置"}, nil
	}
	source, err := openPluginRoot(record.Name)
	if errors.Is(err, os.ErrNotExist) {
		return pluginConfigBackupTarget{status: "missing", reason: "插件库中没有此插件"}, nil
	}
	if err != nil {
		return pluginConfigBackupTarget{}, err
	}
	source.Close()
	deploymentID := record.DeploymentID
	if deploymentID == "" {
		// Use the same legacy ID before and after package metadata initialization.
		deploymentID = "legacy-" + uuid.NewSHA1(uuid.NameSpaceOID, []byte(record.Name)).String()
	}
	target := pluginConfigBackupTarget{
		ref:   PluginConfigBackupTargetRef{PluginName: record.Name, DeploymentID: deploymentID},
		files: files, shared: make(map[string]bool),
	}
	for _, other := range state.Enabled {
		if other.Name == record.Name {
			continue
		}
		for file := range deployedPluginConfigClaims(other) {
			target.shared[strings.ToLower(file)] = true
		}
	}
	return target, nil
}

func (target pluginConfigBackupTarget) eligibility(file string) (status, reason string) {
	_, claimed := target.files[file]
	switch {
	case target.status != "":
		return target.status, target.reason
	case !claimed:
		return "missing", "目标插件没有同名配置文件"
	case target.shared[strings.ToLower(file)]:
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

type pluginConfigBackupCvar struct {
	name        string
	value       string
	start, end  int
	valid       bool
	baseline    *string
	min, max    *string
	description string
}

var (
	pluginConfigBackupLine = regexp.MustCompile("[^\r\n]+")
	pluginConfigBackupName = regexp.MustCompile(`^[ \t]*(?:"([a-zA-Z0-9_]+)"|([a-zA-Z0-9_]+))(?:[ \t]|$)`)
	// Keep the value's source span, allowing only one assignment on each line.
	pluginConfigBackupValue = regexp.MustCompile(`^[ \t]*("[^"]*"|[^" \t;]+)[ \t]*(?://.*)?$`)
)

func parsePluginConfigBackupCvars(content string) map[string][]pluginConfigBackupCvar {
	var comments []string
	result := make(map[string][]pluginConfigBackupCvar)
	for _, span := range pluginConfigBackupLine.FindAllStringIndex(content, -1) {
		line := content[span[0]:span[1]]
		trimmed := strings.TrimSpace(line)
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "//") {
			comments = append(comments, trimmed)
			continue
		}
		nameMatch := pluginConfigBackupName.FindStringSubmatchIndex(line)
		if nameMatch == nil {
			comments = nil
			continue
		}
		start, end := nameMatch[2], nameMatch[3]
		if start < 0 {
			start, end = nameMatch[4], nameMatch[5]
		}
		name := line[start:end]
		if isPluginConfigBackupCommand(name) {
			comments = nil
			continue
		}
		cvar := pluginConfigBackupCvar{name: name}
		offset := nameMatch[1]
		if found := pluginConfigBackupValue.FindStringSubmatchIndex(line[offset:]); found != nil {
			start, end := offset+found[2], offset+found[3]
			value := line[start:end]
			if strings.HasPrefix(value, "\"") {
				value = value[1 : len(value)-1]
				cvar.valid = safePluginConfigBackupValue(value)
			} else {
				cvar.valid = !strings.HasPrefix(value, "//") && safePluginConfigBackupValue(value)
			}
			cvar.value, cvar.start, cvar.end = value, span[0]+start, span[0]+end
		}
		cvar.readComments(comments)
		key := strings.ToLower(name)
		result[key] = append(result[key], cvar)
		comments = nil
	}
	return result
}

func isPluginConfigBackupCommand(name string) bool {
	switch strings.ToLower(name) {
	case "alias", "bind", "bindtoggle", "changelevel", "echo", "execifexists", "kick", "kickid", "map",
		"quit", "say", "say_team", "sm_cvar", "sm_exec", "sm_reloadadmins", "sm_rcon", "toggle", "unbind", "unbindall", "wait":
		return true
	default:
		return isConsoleCmdName(name)
	}
}

func (cvar *pluginConfigBackupCvar) readComments(comments []string) {
	var description []string
	for _, comment := range comments {
		if match := defaultRegex.FindStringSubmatch(comment); match != nil {
			cvar.baseline = &match[1]
		} else if match := minRegex.FindStringSubmatch(comment); match != nil {
			cvar.min = &match[1]
		} else if match := maxRegex.FindStringSubmatch(comment); match != nil {
			cvar.max = &match[1]
		} else {
			text := strings.TrimSpace(strings.TrimPrefix(comment, "//"))
			if text != "" && text != "-" && !strings.HasPrefix(text, "This file was auto-generated") && !strings.HasPrefix(text, "ConVars for plugin") {
				description = append(description, text)
			}
		}
	}
	cvar.description = strings.Join(description, "\n")
}

func safePluginConfigBackupValue(value string) bool {
	// Avoid ambiguous quoting across Source cfg readers. A quote or trailing
	// backslash could terminate or escape the quotes used on the target line.
	return utf8.ValidString(value) && !strings.Contains(value, "\"") &&
		!strings.HasSuffix(value, "\\") && strings.IndexFunc(value, unicode.IsControl) < 0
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
		current, _, err := readPluginTextFile(game, configPath)
		if err != nil {
			continue
		}
		var bundled map[string][]pluginConfigBackupCvar
		if original, _, err := readPluginTextFile(source, configPath); err == nil {
			bundled = parsePluginConfigBackupCvars(original.Content)
		}
		for name, entries := range parsePluginConfigBackupCvars(current.Content) {
			if len(entries) != 1 || !entries[0].valid {
				continue
			}
			cvar := entries[0]
			baseline := cvar.baseline
			if original := bundled[name]; len(original) == 1 && original[0].valid {
				baseline = &original[0].value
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

type pluginConfigBackupReplacement struct {
	start, end int
	value      string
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
	if !target.files[file].currentForApply(game, configPath) {
		for _, index := range indices {
			items[index].Status, items[index].Reason = "missing", "等待当前版本生成或更新配置文件"
		}
		return nil, config.Revision
	}
	cvars := parsePluginConfigBackupCvars(config.Content)
	replacements := make([]pluginConfigBackupReplacement, 0, len(indices))
	readyIndices := make([]int, 0, len(indices))
	for _, index := range indices {
		item := &items[index]
		matches := cvars[strings.ToLower(item.Name)]
		switch {
		case len(matches) > 1:
			item.Status, item.Reason = "incompatible", "目标配置中有重复项"
		case len(matches) == 0 || matches[0].name != item.Name:
			item.Status, item.Reason = "missing", "目标文件中没有同名配置项"
		case !matches[0].valid:
			item.Status, item.Reason = "incompatible", "目标配置格式不支持安全替换"
		default:
			cvar := matches[0]
			item.CurrentValue = &cvar.value
			switch {
			case cvar.value == item.Value:
				item.Status = "same"
			case !safePluginConfigBackupValue(item.Value):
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
				replacements = append(replacements, pluginConfigBackupReplacement{cvar.start, cvar.end, item.Value})
				readyIndices = append(readyIndices, index)
			}
		}
	}
	if len(replacements) == 0 {
		return nil, config.Revision
	}
	encoded, err := renderPluginConfigBackupFile(config, replacements)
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

func renderPluginConfigBackupFile(config PluginTextConfig, replacements []pluginConfigBackupReplacement) ([]byte, error) {
	sort.Slice(replacements, func(i, j int) bool { return replacements[i].start < replacements[j].start })
	var content strings.Builder
	if config.BOM {
		content.WriteString("\ufeff")
	}
	offset := 0
	for _, replacement := range replacements {
		if replacement.start < offset {
			return nil, ErrInvalidPluginConfigBackup
		}
		content.WriteString(config.Content[offset:replacement.start])
		content.WriteByte('"')
		content.WriteString(replacement.value)
		content.WriteByte('"')
		offset = replacement.end
	}
	content.WriteString(config.Content[offset:])
	encoded := []byte(content.String())
	if config.Encoding == "gbk" {
		var err error
		encoded, err = simplifiedchinese.GBK.NewEncoder().Bytes(encoded)
		if err != nil {
			return nil, err
		}
	}
	if len(encoded) > MaxPluginTextConfigBytes {
		return nil, ErrPluginConfigNotEditable
	}
	return encoded, nil
}
