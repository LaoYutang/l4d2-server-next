package logic

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"golang.org/x/text/encoding/simplifiedchinese"
	"golang.org/x/text/transform"
)

const (
	PluginStorePathEnv = "L4D2_PLUGIN_STORE_PATH"
	DefaultStorePath   = "./plugins"
	ConfigFileName     = "plugins.yaml"
	PluginsKey         = "enabled_plugins"
	DownloadTempDir    = ".download_temp"
	SMXPluginRelDir    = "addons/sourcemod/plugins"
)

type Plugin struct {
	Name         string             `json:"name"`
	Status       string             `json:"status"` // "enabled" or "disabled"
	Description  string             `json:"description"`
	Source       string             `json:"source"` // "panel", "store", or "upload"
	HasSMX       bool               `json:"has_smx"`
	HasConfig    bool               `json:"has_config"`
	Type         string             `json:"type"`
	ConfigMode   string             `json:"config_mode"`
	ConfigAccess PluginConfigAccess `json:"config_access"`
	TypeError    string             `json:"type_error,omitempty"`
}

type PluginConfig struct {
	Name           string         `yaml:"name"`
	Files          []string       `yaml:"files"`
	DeploymentID   string         `yaml:"deployment_id,omitempty"`
	DeploymentMode string         `yaml:"deployment_mode,omitempty"`
	VPKFile        string         `yaml:"vpk_file,omitempty"`
	ConfigFiles    []string       `yaml:"config_files,omitempty"`
	Extra          map[string]any `yaml:",inline"`
}

func getStorePath() string {
	path := os.Getenv(PluginStorePathEnv)
	if path == "" {
		// Check for local plugins directory for testing
		if _, err := os.Stat("./plugins"); err == nil {
			if abs, err := filepath.Abs("./plugins"); err == nil {
				return abs
			}
		}
		// Check for backend/plugins (if running from project root)
		if _, err := os.Stat("backend/plugins"); err == nil {
			if abs, err := filepath.Abs("backend/plugins"); err == nil {
				return abs
			}
		}
		return DefaultStorePath
	}
	return path
}

func getConfigPath() string {
	// Store config in plugins path as requested
	return filepath.Join(getStorePath(), ConfigFileName)
}

func GetPlugins() ([]Plugin, error) {
	return GetPluginsForConfigAccess(PluginConfigManage)
}

func GetPluginsForConfigAccess(access PluginConfigAccess) ([]Plugin, error) {
	if access != PluginConfigManage && access != PluginConfigTemporary {
		return nil, ErrPluginConfigPath
	}
	defer acquirePluginOperation()()
	state, failures, err := initPluginMetadataLocked()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(getStorePath())
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	names, enabled := map[string]bool{}, map[string]bool{}
	for _, p := range state.Enabled {
		names[p.Name], enabled[p.Name] = true, true
	}
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			names[e.Name()] = true
		}
	}
	result := make([]Plugin, 0, len(names))
	for name := range names {
		p := Plugin{Name: name, Status: "disabled", Source: "panel", Type: "unknown", ConfigMode: "none", ConfigAccess: PluginConfigNone}
		if enabled[name] {
			p.Status = "enabled"
		}
		if source, ok := state.Sources[name].(string); ok && source != "" {
			p.Source = source
		}
		if m := state.metadata(name); m != nil && validPluginType(m.Type) {
			p.Type = m.Type
		}
		p.TypeError = failures[name]
		root, err := openPluginRoot(name)
		if err != nil {
			p.Description = "Source missing"
		} else {
			root.Close()
		}
		p.HasSMX = pluginHasSMX(name)
		if enabled[name] && p.TypeError == "" {
			if access == PluginConfigTemporary {
				if p.Type != "nut" {
					configs, _ := temporaryPluginConfigs(state, name, "", true)
					p.HasConfig = len(configs) > 0
				}
			} else {
				p.HasConfig = pluginHasConfig(state, name)
			}
			if p.HasConfig {
				p.ConfigAccess = access
				p.ConfigMode = "sm"
				if p.Type == "nut" {
					p.ConfigMode = "text"
				}
			}
		}
		result = append(result, p)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result, nil
}

func pluginHasSMX(name string) bool {
	plugins, err := listPluginSMXIDs(name)
	return err == nil && len(plugins) > 0
}

func listPluginSMXIDs(name string) ([]string, error) {
	if err := validatePluginName(name); err != nil {
		return nil, err
	}
	root := filepath.Join(getStorePath(), name, "left4dead2", filepath.FromSlash(SMXPluginRelDir))
	if _, err := os.Stat(root); err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}

	var pluginIDs []string
	err := filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}

		if info.IsDir() {
			if strings.EqualFold(info.Name(), "disabled") && path != root {
				return filepath.SkipDir
			}
			return nil
		}

		if !strings.EqualFold(filepath.Ext(info.Name()), ".smx") {
			return nil
		}

		relPath, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}

		pluginID := filepath.ToSlash(relPath)
		pluginIDs = append(pluginIDs, pluginID)
		return nil
	})
	if err != nil {
		return nil, err
	}

	sort.Strings(pluginIDs)
	return pluginIDs, nil
}

// Convert zip filename from possible GBK to UTF-8
func decodeZipName(name string) string {
	if utf8.ValidString(name) {
		return name
	}
	// Try GBK
	decoder := simplifiedchinese.GBK.NewDecoder()
	utf8Name, _, err := transform.String(decoder, name)
	if err == nil {
		return utf8Name
	}
	// Fallback to original if conversion fails
	return name
}

func isJunkFile(name string) bool {
	if strings.HasPrefix(name, "__MACOSX/") {
		return true
	}
	if strings.HasSuffix(name, ".DS_Store") {
		return true
	}
	return false
}

func isPluginRootMarkdown(name string) bool {
	name = strings.Trim(name, "/")
	return name != "" && !strings.Contains(name, "/") && strings.HasSuffix(strings.ToLower(name), ".md")
}

// Root documents stay in the plugin library. Only Markdown is used for the README.
func isPluginRootDocument(name string, mode os.FileMode) bool {
	return mode.IsRegular() && (name == "LICENSE" || isPluginRootMarkdown(name))
}

func normalizeRelPath(relPath string) string {
	return strings.ToLower(strings.ReplaceAll(relPath, "\\", "/"))
}

func EnablePlugin(name string) error {
	release, err := beginPluginMutation()
	if err != nil {
		return err
	}
	defer release()
	return deployPlugin(name)
}

func DisablePlugin(name string) error {
	release, err := beginPluginMutation()
	if err != nil {
		return err
	}
	defer release()
	return undeployPlugin(name)
}

func EnableAndLoadPlugin(name string) error {
	release, err := beginPluginMutation()
	if err != nil {
		return err
	}
	defer release()
	smxPlugins, err := listPluginSMXIDs(name)
	if err != nil {
		return fmt.Errorf("failed to scan smx plugins: %v", err)
	}
	if len(smxPlugins) == 0 {
		return fmt.Errorf("plugin %s does not contain smx files", name)
	}
	enabled, err := isPluginEnabled(name)
	if err != nil {
		return fmt.Errorf("failed to check plugin status: %w", err)
	}
	if enabled {
		return fmt.Errorf("plugin %s is already enabled", name)
	}

	return loadPluginRuntimeBatch(name, smxPlugins, true)
}

func LoadPlugin(name string) error {
	release, err := beginPluginMutation()
	if err != nil {
		return err
	}
	defer release()
	enabled, err := isPluginEnabled(name)
	if err != nil {
		return fmt.Errorf("failed to check plugin status: %v", err)
	}
	if !enabled {
		return fmt.Errorf("plugin %s is not enabled", name)
	}

	smxPlugins, err := listPluginSMXIDs(name)
	if err != nil {
		return fmt.Errorf("failed to scan smx plugins: %v", err)
	}
	if len(smxPlugins) == 0 {
		return fmt.Errorf("plugin %s does not contain smx files", name)
	}

	return loadPluginRuntimeBatch(name, smxPlugins, false)
}

func loadPluginRuntimeBatch(name string, filenames []string, deploy bool) error {
	before := make([]pluginRuntimeState, len(filenames))
	hadOriginal := false
	// Query every target before deployment or any load. Without this baseline a
	// success receipt could refer to replacement of a pre-existing error instance.
	for i, filename := range filenames {
		state, err := querySourceModPluginState(filename)
		if err != nil || state == pluginRuntimeUnknown {
			return fmt.Errorf("%w: 无法确认 %s 原有状态，未执行加载: %v", ErrPluginResultUnknown, filename, err)
		}
		before[i] = state
		hadOriginal = hadOriginal || state != pluginRuntimeAbsent
	}
	if deploy {
		if err := deployPlugin(name); err != nil {
			return err
		}
	}

	newPlugins := make([]string, 0, len(filenames))
	for i, filename := range filenames {
		owned, err := loadSourceModPlugin(filename, before[i])
		if owned {
			// Include the current item before checking its final state: it may have
			// loaded and then entered an error state during initialization.
			newPlugins = append(newPlugins, filename)
		}
		if err == nil {
			continue
		}
		if errors.Is(err, ErrPluginResultUnknown) {
			return fmt.Errorf("插件 %s 加载结果未确认，已保留部署及运行实例，请核查后再操作: %w", filename, err)
		}
		loadErr := fmt.Errorf("load smx plugin %s failed: %w", filename, err)
		rollbackErr := rollbackNewSourceModPlugins(newPlugins)
		if rollbackErr != nil {
			return errors.Join(loadErr, fmt.Errorf("回滚未完成，部署已保留: %w", rollbackErr))
		}
		if deploy && !hadOriginal {
			// A failed load may leave a registered error object, or an external
			// operator may have loaded another target since preflight. Do not
			// remove files while any target still exists or cannot be queried.
			for _, target := range filenames {
				state, queryErr := querySourceModPluginState(target)
				if queryErr != nil || state != pluginRuntimeAbsent {
					return errors.Join(loadErr, fmt.Errorf("%w: 无法确认 %s 已清理，部署已保留: %v", ErrPluginResultUnknown, target, queryErr))
				}
			}
			if err := undeployPlugin(name); err != nil {
				return errors.Join(loadErr, fmt.Errorf("disable rollback failed: %w", err))
			}
		} else if deploy {
			return fmt.Errorf("%w; 原有插件实例未卸载，部署已保留", loadErr)
		}
		return loadErr
	}
	return nil
}

func ReloadPlugin(name string) error {
	release, err := beginPluginMutation()
	if err != nil {
		return err
	}
	defer release()
	enabled, err := isPluginEnabled(name)
	if err != nil {
		return fmt.Errorf("failed to check plugin status: %v", err)
	}
	if !enabled {
		return fmt.Errorf("plugin %s is not enabled", name)
	}

	smxPlugins, err := listPluginSMXIDs(name)
	if err != nil {
		return fmt.Errorf("failed to scan smx plugins: %v", err)
	}
	if len(smxPlugins) == 0 {
		return fmt.Errorf("plugin %s does not contain smx files", name)
	}

	for _, pluginID := range smxPlugins {
		if err := runSourceModPluginCommand("reload", pluginID); err != nil {
			return fmt.Errorf("reload smx plugin %s failed: %v", pluginID, err)
		}
	}

	return nil
}

func isPluginEnabled(name string) (bool, error) {
	defer acquirePluginOperation()()
	state, err := readPluginState()
	if err != nil {
		return false, err
	}
	for _, p := range state.Enabled {
		if p.Name == name {
			return true, nil
		}
	}
	return false, nil
}

func pluginExistsInStore(name string) (bool, error) {
	entries, err := os.ReadDir(getStorePath())
	if err != nil {
		if os.IsNotExist(err) {
			return false, nil
		}
		return false, err
	}

	for _, entry := range entries {
		if entry.IsDir() && entry.Name() == name && entry.Name() != DownloadTempDir {
			return true, nil
		}
	}
	return false, nil
}

func UnloadPlugin(name string) error {
	release, err := beginPluginMutation()
	if err != nil {
		return err
	}
	defer release()
	enabled, err := isPluginEnabled(name)
	if err != nil {
		return fmt.Errorf("failed to check plugin status: %v", err)
	}
	if enabled {
		return fmt.Errorf("plugin %s is not disabled", name)
	}

	exists, err := pluginExistsInStore(name)
	if err != nil {
		return fmt.Errorf("failed to check plugin directory: %v", err)
	}
	if !exists {
		return fmt.Errorf("plugin %s does not exist", name)
	}

	smxPlugins, err := listPluginSMXIDs(name)
	if err != nil {
		return fmt.Errorf("failed to scan smx plugins: %v", err)
	}
	if len(smxPlugins) == 0 {
		return fmt.Errorf("plugin %s does not contain smx files", name)
	}

	_, err = unloadSMXPlugins(smxPlugins)
	return err
}

func DisableAndUnloadPlugin(name string) error {
	release, err := beginPluginMutation()
	if err != nil {
		return err
	}
	defer release()
	smxPlugins, err := listPluginSMXIDs(name)
	if err != nil {
		return fmt.Errorf("failed to scan smx plugins: %v", err)
	}
	if len(smxPlugins) == 0 {
		return fmt.Errorf("plugin %s does not contain smx files", name)
	}

	unloadedPlugins, err := unloadSMXPlugins(smxPlugins)
	if err != nil {
		return err
	}

	if err := undeployPlugin(name); err != nil {
		rollbackErr := rollbackUnloadedSMXPlugins(unloadedPlugins)
		if rollbackErr != nil {
			return fmt.Errorf("disable plugin %s failed: %v; rollback failed: %v", name, err, rollbackErr)
		}
		return err
	}

	return nil
}

func unloadSMXPlugins(smxPlugins []string) ([]string, error) {
	unloadedPlugins := make([]string, 0, len(smxPlugins))
	for i := len(smxPlugins) - 1; i >= 0; i-- {
		pluginID := smxPlugins[i]
		if err := runSourceModPluginCommand("unload", pluginID); err != nil {
			rollbackErr := rollbackUnloadedSMXPlugins(unloadedPlugins)
			if rollbackErr != nil {
				return nil, fmt.Errorf("unload smx plugin %s failed: %v; rollback failed: %v", pluginID, err, rollbackErr)
			}
			return nil, fmt.Errorf("unload smx plugin %s failed: %v", pluginID, err)
		}
		unloadedPlugins = append(unloadedPlugins, pluginID)
	}

	return unloadedPlugins, nil
}

func runSourceModPluginCommand(action, pluginID string) error {
	cmd := fmt.Sprintf("sm plugins %s %s", action, quoteSourceModArg(pluginID))
	res, err := executePluginRconCommand(cmd)
	if err != nil {
		return err
	}
	if sourceModPluginCommandFailed(res) {
		return fmt.Errorf("%s", strings.TrimSpace(res))
	}
	return nil
}

func quoteSourceModArg(value string) string {
	escaped := strings.ReplaceAll(value, `\`, `\\`)
	escaped = strings.ReplaceAll(escaped, `"`, `\"`)
	return `"` + escaped + `"`
}

func sourceModPluginCommandFailed(output string) bool {
	lower := strings.ToLower(strings.TrimSpace(output))
	if lower == "" {
		return false
	}

	failureMarkers := []string{
		"unknown command",
		"no such command",
		"failed",
		"error",
		"not found",
		"invalid",
		"could not",
		"unable to",
		"is not loaded",
		"no matching plugin",
	}
	for _, marker := range failureMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func rollbackUnloadedSMXPlugins(pluginIDs []string) error {
	var errs []string
	for i := len(pluginIDs) - 1; i >= 0; i-- {
		if err := runSourceModPluginCommand("load", pluginIDs[i]); err != nil {
			errs = append(errs, fmt.Sprintf("%s: %v", pluginIDs[i], err))
		}
	}
	if len(errs) == 0 {
		return nil
	}
	return fmt.Errorf("%s", strings.Join(errs, "; "))
}

func appendRollbackError(existing error, next error) error {
	if next == nil {
		return existing
	}
	if existing == nil {
		return next
	}
	return fmt.Errorf("%v; %v", existing, next)
}

func DeletePlugin(name string) error {
	release, err := beginPluginMutation()
	if err != nil {
		return err
	}
	defer release()
	defer acquirePluginOperation()()
	if err := validatePluginName(name); err != nil {
		return err
	}
	state, err := readPluginState()
	if err != nil {
		return err
	}
	for _, p := range state.Enabled {
		if p.Name == name {
			return fmt.Errorf("cannot delete enabled plugin, disable it first")
		}
	}
	root, err := os.OpenRoot(getStorePath())
	if err != nil {
		return err
	}
	defer root.Close()
	tombstone := ".delete-" + name
	if _, err := root.Lstat(tombstone); !os.IsNotExist(err) {
		return fmt.Errorf("上次删除尚未清理: %s", tombstone)
	}
	if err := root.Rename(name, tombstone); err != nil {
		return err
	}
	for i, m := range state.Metadata {
		if m.Name == name {
			state.Metadata = append(state.Metadata[:i], state.Metadata[i+1:]...)
			break
		}
	}
	delete(state.Sources, name)
	if err := state.save(); err != nil {
		return appendRollbackError(err, root.Rename(tombstone, name))
	}
	return root.RemoveAll(tombstone)
}

func EnablePlugins(names []string) error {
	var errs []string
	for _, name := range names {
		if err := EnablePlugin(name); err != nil {
			errs = append(errs, fmt.Sprintf("failed to enable %s: %v", name, err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

func DisablePlugins(names []string) error {
	var errs []string
	for _, name := range names {
		if err := DisablePlugin(name); err != nil {
			errs = append(errs, fmt.Sprintf("failed to disable %s: %v", name, err))
		}
	}
	if len(errs) > 0 {
		return fmt.Errorf("%s", strings.Join(errs, "; "))
	}
	return nil
}

func GetPluginReadme(name string) (content string, fileName string, err error) {
	defer acquirePluginOperation()()
	if err := validatePluginName(name); err != nil {
		return "", "", err
	}
	storePath := getStorePath()
	pluginDir := filepath.Join(storePath, name)

	entries, err := os.ReadDir(pluginDir)
	if err != nil {
		return "", "", fmt.Errorf("插件目录不存在: %s", name)
	}

	var mdFiles []string
	for _, e := range entries {
		if !e.IsDir() && strings.HasSuffix(strings.ToLower(e.Name()), ".md") {
			mdFiles = append(mdFiles, e.Name())
		}
	}

	if len(mdFiles) == 0 {
		return "", "", fmt.Errorf("插件 %s 没有说明文档", name)
	}

	// Prefer README.md
	selectedFile := mdFiles[0]
	for _, f := range mdFiles {
		if strings.EqualFold(f, "README.md") {
			selectedFile = f
			break
		}
	}

	data, err := os.ReadFile(filepath.Join(pluginDir, selectedFile))
	if err != nil {
		return "", "", fmt.Errorf("读取说明文档失败: %v", err)
	}

	return string(data), selectedFile, nil
}

func copyFile(src, dst string) error {
	sourceFile, err := os.Open(src)
	if err != nil {
		return err
	}
	defer sourceFile.Close()

	destFile, err := os.Create(dst)
	if err != nil {
		return err
	}
	defer destFile.Close()

	if _, err = io.Copy(destFile, sourceFile); err != nil {
		return err
	}
	return destFile.Sync()
}
