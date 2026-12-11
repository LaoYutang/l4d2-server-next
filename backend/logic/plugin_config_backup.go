package logic

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"l4d2-manager-next/consts"
	"os"
	"slices"
	"sort"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

const pluginConfigBackupFile = ".plugin-config-backups.json"

var (
	ErrPluginConfigBackupNotFound = errors.New("未找到插件配置备份")
	ErrPluginConfigBackupConflict = errors.New("目标配置已变化，请重新预览")
	ErrInvalidPluginConfigBackup  = errors.New("无效的插件配置备份请求")
)

type PluginConfigBackupItemKey struct {
	FileName string `json:"file_name"`
	Name     string `json:"name"`
}

type PluginConfigBackupCandidate struct {
	PluginConfigBackupItemKey
	Value         string  `json:"value"`
	BaselineValue *string `json:"baseline_value"`
	Changed       bool    `json:"changed"`
	Description   string  `json:"description,omitempty"`
}

type PluginConfigBackupItem struct {
	PluginConfigBackupItemKey
	Value string `json:"value"`
}

type PluginConfigBackupSummary struct {
	ID         string `json:"id"`
	PluginName string `json:"plugin_name"`
	Note       string `json:"note,omitempty"`
	CreatedAt  int64  `json:"created_at"`
	ItemCount  int    `json:"item_count"`
}

type PluginConfigBackupDetail struct {
	PluginConfigBackupSummary
	Items []PluginConfigBackupItem `json:"items"`
}

// Keep previous labels on disk when saving or deleting another snapshot.
type storedPluginConfigBackup struct {
	PluginConfigBackupDetail
	LegacyAuthor  json.RawMessage `json:"author,omitempty"`
	LegacyVersion json.RawMessage `json:"version,omitempty"`
}

type PluginConfigBackupTargetRef struct {
	PluginName   string `json:"plugin_name"`
	DeploymentID string `json:"deployment_id"`
}

type PluginConfigBackupPreviewItem struct {
	PluginConfigBackupItem
	CurrentValue *string `json:"current_value"`
	Status       string  `json:"status"`
	Reason       string  `json:"reason,omitempty"`
}

type PluginConfigBackupPreview struct {
	ID           string                          `json:"id"`
	PluginName   string                          `json:"plugin_name"`
	Target       PluginConfigBackupTargetRef     `json:"target"`
	PreviewToken string                          `json:"preview_token"`
	Items        []PluginConfigBackupPreviewItem `json:"items"`
}

func readPluginConfigBackups() ([]storedPluginConfigBackup, error) {
	root, err := os.OpenRoot(getStorePath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer root.Close()
	if err := checkPluginFile(root, pluginConfigBackupFile, false); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	data, err := root.ReadFile(pluginConfigBackupFile)
	if err != nil {
		return nil, err
	}
	var backups []storedPluginConfigBackup
	if err := json.Unmarshal(data, &backups); err != nil {
		return nil, fmt.Errorf("读取插件配置备份: %w", err)
	}
	return backups, nil
}

func writePluginConfigBackups(backups []storedPluginConfigBackup) error {
	root, err := os.OpenRoot(getStorePath())
	if err != nil {
		return err
	}
	defer root.Close()
	data, err := json.MarshalIndent(backups, "", "  ")
	if err != nil {
		return err
	}
	return atomicPluginTextWrite(root, pluginConfigBackupFile, data, 0600)
}

func pluginConfigBackupIndex(backups []storedPluginConfigBackup, id string) (int, error) {
	parsed, err := uuid.Parse(id)
	if err != nil || parsed.Version() != 4 || parsed.String() != id {
		return 0, ErrInvalidPluginConfigBackup
	}
	for i, backup := range backups {
		if backup.ID == id {
			return i, nil
		}
	}
	return 0, ErrPluginConfigBackupNotFound
}

func getPluginConfigBackup(id string) (PluginConfigBackupDetail, error) {
	backups, err := readPluginConfigBackups()
	if err != nil {
		return PluginConfigBackupDetail{}, err
	}
	index, err := pluginConfigBackupIndex(backups, id)
	if err != nil {
		return PluginConfigBackupDetail{}, err
	}
	return backups[index].PluginConfigBackupDetail, nil
}

func ListPluginConfigBackups(pluginName string) ([]PluginConfigBackupSummary, error) {
	if pluginName != "" && validatePluginName(pluginName) != nil {
		return nil, ErrInvalidPluginConfigBackup
	}
	defer acquirePluginOperation()()
	backups, err := readPluginConfigBackups()
	if err != nil {
		return nil, err
	}
	result := make([]PluginConfigBackupSummary, 0, len(backups))
	for _, backup := range backups {
		if pluginName == "" || backup.PluginName == pluginName {
			result = append(result, backup.PluginConfigBackupSummary)
		}
	}
	return result, nil
}

func GetPluginConfigBackup(id string) (PluginConfigBackupDetail, error) {
	defer acquirePluginOperation()()
	return getPluginConfigBackup(id)
}

func DeletePluginConfigBackup(id string) error {
	defer acquirePluginOperation()()
	backups, err := readPluginConfigBackups()
	if err != nil {
		return err
	}
	index, err := pluginConfigBackupIndex(backups, id)
	if err != nil {
		return err
	}
	return writePluginConfigBackups(append(backups[:index], backups[index+1:]...))
}

func ListPluginConfigBackupCandidates(pluginName string) ([]PluginConfigBackupCandidate, error) {
	defer acquirePluginOperation()()
	source, err := pluginConfigBackupTargetFor(pluginName)
	if err != nil {
		return nil, err
	}
	return listPluginConfigBackupCandidates(source)
}

func CreatePluginConfigBackup(pluginName, note string, items []PluginConfigBackupItemKey) (PluginConfigBackupSummary, error) {
	note = strings.TrimSpace(note)
	if len(items) == 0 || utf8.RuneCountInString(note) > 256 || strings.IndexFunc(note, unicode.IsControl) >= 0 {
		return PluginConfigBackupSummary{}, ErrInvalidPluginConfigBackup
	}
	defer acquirePluginOperation()()
	source, err := pluginConfigBackupTargetFor(pluginName)
	if err != nil {
		return PluginConfigBackupSummary{}, err
	}
	candidates, err := listPluginConfigBackupCandidates(source)
	if err != nil {
		return PluginConfigBackupSummary{}, err
	}
	byKey := make(map[PluginConfigBackupItemKey]PluginConfigBackupCandidate, len(candidates))
	for _, candidate := range candidates {
		byKey[candidate.PluginConfigBackupItemKey] = candidate
	}
	backup := PluginConfigBackupDetail{
		PluginConfigBackupSummary: PluginConfigBackupSummary{
			ID: uuid.NewString(), PluginName: pluginName, Note: note,
			CreatedAt: time.Now().Unix(), ItemCount: len(items),
		},
		Items: make([]PluginConfigBackupItem, 0, len(items)),
	}
	for _, key := range items {
		candidate, ok := byKey[key]
		if !ok {
			return PluginConfigBackupSummary{}, fmt.Errorf("%w：存在重复或不可备份的配置项", ErrInvalidPluginConfigBackup)
		}
		delete(byKey, key)
		backup.Items = append(backup.Items, PluginConfigBackupItem{PluginConfigBackupItemKey: key, Value: candidate.Value})
	}
	backups, err := readPluginConfigBackups()
	if err != nil {
		return PluginConfigBackupSummary{}, err
	}
	if err := writePluginConfigBackups(append([]storedPluginConfigBackup{{PluginConfigBackupDetail: backup}}, backups...)); err != nil {
		return PluginConfigBackupSummary{}, err
	}
	return backup.PluginConfigBackupSummary, nil
}

func ListPluginConfigBackupTargets(id string) ([]PluginConfigBackupTargetRef, error) {
	defer acquirePluginOperation()()
	backup, err := getPluginConfigBackup(id)
	if err != nil {
		return nil, err
	}
	state, err := readPluginState()
	if err != nil {
		return nil, err
	}
	result := make([]PluginConfigBackupTargetRef, 0)
	if len(state.Enabled) == 0 {
		return result, nil
	}
	game, err := os.OpenRoot(consts.GamePath)
	if err != nil {
		return nil, err
	}
	defer game.Close()
	for _, record := range state.Enabled {
		files := deployedPluginConfigClaims(record)
		if !slices.ContainsFunc(backup.Items, func(item PluginConfigBackupItem) bool {
			_, claimed := files[item.FileName]
			return claimed
		}) {
			continue
		}
		target, err := enabledPluginConfigBackupTarget(state, record, files)
		if err != nil || target.status != "" {
			continue
		}
		preview, _, err := planPluginConfigBackup(game, backup, target)
		if err != nil {
			return nil, err
		}
		if slices.ContainsFunc(preview.Items, func(item PluginConfigBackupPreviewItem) bool {
			return item.Status == "ready" || item.Status == "same"
		}) {
			result = append(result, target.ref)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].PluginName < result[j].PluginName })
	return result, nil
}

func resolvePluginConfigBackupTarget(ref PluginConfigBackupTargetRef) (pluginConfigBackupTarget, error) {
	deploymentID, legacy := strings.CutPrefix(ref.DeploymentID, "legacy-")
	parsed, err := uuid.Parse(deploymentID)
	expectedVersion := uuid.Version(4)
	if legacy {
		expectedVersion = 5
	}
	if validatePluginName(ref.PluginName) != nil || err != nil || parsed.Version() != expectedVersion || parsed.String() != deploymentID {
		return pluginConfigBackupTarget{}, ErrInvalidPluginConfigBackup
	}
	target, err := pluginConfigBackupTargetFor(ref.PluginName)
	if err != nil {
		return target, err
	}
	if target.status != "" || target.ref != ref {
		return pluginConfigBackupTarget{}, ErrPluginConfigBackupConflict
	}
	return target, nil
}

func PreviewPluginConfigBackup(id string, ref PluginConfigBackupTargetRef) (PluginConfigBackupPreview, error) {
	defer acquirePluginOperation()()
	backup, err := getPluginConfigBackup(id)
	if err != nil {
		return PluginConfigBackupPreview{}, err
	}
	target, err := resolvePluginConfigBackupTarget(ref)
	if err != nil {
		return PluginConfigBackupPreview{}, err
	}
	game, err := os.OpenRoot(consts.GamePath)
	if err != nil {
		return PluginConfigBackupPreview{}, err
	}
	defer game.Close()
	preview, _, err := planPluginConfigBackup(game, backup, target)
	return preview, err
}

type pluginConfigBackupWrite struct {
	path     string
	revision string
	mode     os.FileMode
	content  []byte
}

func ApplyPluginConfigBackup(id string, ref PluginConfigBackupTargetRef, previewToken string) (applied int, returnErr error) {
	if previewToken == "" {
		return 0, ErrInvalidPluginConfigBackup
	}
	release, err := beginPluginMutation()
	if err != nil {
		return 0, err
	}
	defer release()
	defer acquirePluginOperation()()
	backup, err := getPluginConfigBackup(id)
	if err != nil {
		return 0, err
	}
	target, err := resolvePluginConfigBackupTarget(ref)
	if err != nil {
		return 0, err
	}
	game, err := os.OpenRoot(consts.GamePath)
	if err != nil {
		return 0, err
	}
	defer game.Close()
	preview, writes, err := planPluginConfigBackup(game, backup, target)
	if err != nil {
		return 0, err
	}
	if preview.PreviewToken != previewToken {
		return 0, ErrPluginConfigBackupConflict
	}
	if len(writes) == 0 {
		return 0, nil
	}
	tx, err := newPluginFileTransaction(game)
	if err != nil {
		return 0, err
	}
	defer tx.finish(&returnErr)
	for _, write := range writes {
		current, _, err := readPluginTextFile(game, write.path)
		if err != nil || current.Revision != write.revision {
			return 0, ErrPluginConfigBackupConflict
		}
		if err := tx.remember(write.path); err != nil {
			return 0, err
		}
		if err := atomicPluginTextWrite(game, write.path, write.content, write.mode); err != nil {
			return 0, err
		}
	}
	for _, item := range preview.Items {
		if item.Status == "ready" {
			applied++
		}
	}
	return applied, nil
}

func planPluginConfigBackup(game *os.Root, backup PluginConfigBackupDetail, target pluginConfigBackupTarget) (PluginConfigBackupPreview, []pluginConfigBackupWrite, error) {
	preview := PluginConfigBackupPreview{ID: backup.ID, PluginName: backup.PluginName, Target: target.ref, Items: make([]PluginConfigBackupPreviewItem, len(backup.Items))}
	byFile := make(map[string][]int)
	for index, item := range backup.Items {
		preview.Items[index].PluginConfigBackupItem = item
		byFile[item.FileName] = append(byFile[item.FileName], index)
	}
	files := make([]string, 0, len(byFile))
	for file := range byFile {
		files = append(files, file)
	}
	sort.Strings(files)
	revisions := make(map[string]string, len(files))
	writes := make([]pluginConfigBackupWrite, 0, len(files))
	for _, file := range files {
		write, revision := planPluginConfigBackupFile(game, target, file, byFile[file], preview.Items)
		revisions[file] = revision
		if write != nil {
			writes = append(writes, *write)
		}
	}
	tokenData, err := json.Marshal(struct {
		BackupID  string
		Target    PluginConfigBackupTargetRef
		Items     []PluginConfigBackupPreviewItem
		Revisions map[string]string
	}{backup.ID, target.ref, preview.Items, revisions})
	if err != nil {
		return preview, nil, err
	}
	preview.PreviewToken = fmt.Sprintf("%x", sha256.Sum256(tokenData))
	return preview, writes, nil
}
