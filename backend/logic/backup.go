package logic

import (
	"bytes"
	"fmt"
	"io"
	"l4d2-manager-next/consts"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"time"

	"gopkg.in/yaml.v3"
)

const BackupFileName = "backups.yaml"
const backupFileMode = 0644

var backupMutex sync.Mutex

type BackupCvar struct {
	Value         string  `yaml:"value" json:"value"`
	OriginalValue *string `yaml:"-" json:"original_value,omitempty"`
	Default       string  `yaml:"default,omitempty" json:"default,omitempty"`
	Min           string  `yaml:"min,omitempty" json:"min,omitempty"`
	Max           string  `yaml:"max,omitempty" json:"max,omitempty"`
	Description   string  `yaml:"description,omitempty" json:"description,omitempty"`
}

type BackupPluginConfig struct {
	Name  string                `yaml:"name" json:"name"`
	Cvars map[string]BackupCvar `yaml:"cvars" json:"cvars"`
}

type BackupPlugin struct {
	Name        string               `yaml:"name" json:"name"`
	Configs     []BackupPluginConfig `yaml:"configs" json:"configs"`
	TextConfigs []PluginTextBackup   `yaml:"text_configs,omitempty" json:"text_configs,omitempty"`
}

type BackupAdmin struct {
	SteamID string `yaml:"steamid" json:"steamid"`
	Remark  string `yaml:"remark,omitempty" json:"remark,omitempty"`
}

type BackupServerInfo struct {
	Hostname string `yaml:"hostname" json:"hostname"`
	Motd     string `yaml:"motd" json:"motd"`
	Host     string `yaml:"host" json:"host"`
}

type BackupServerConfig struct {
	Hidden           bool     `yaml:"hidden" json:"hidden"`
	LobbyConnectOnly bool     `yaml:"lobby_connect_only" json:"lobby_connect_only"`
	SteamGroup       string   `yaml:"steam_group,omitempty" json:"steam_group,omitempty"`
	CustomConfig     []string `yaml:"custom_config,omitempty" json:"custom_config,omitempty"`
}

type BackupConfig struct {
	Backups []BackupEntry `yaml:"backups"`
}

type BackupEntry struct {
	Name         string              `yaml:"name" json:"name"`
	CreatedAt    int64               `yaml:"created_at" json:"created_at"`
	Plugins      []BackupPlugin      `yaml:"plugins" json:"plugins"`
	Admins       *[]BackupAdmin      `yaml:"admins,omitempty" json:"admins,omitempty"`
	ServerInfo   *BackupServerInfo   `yaml:"server_info,omitempty" json:"server_info,omitempty"`
	ServerConfig *BackupServerConfig `yaml:"server_config,omitempty" json:"server_config,omitempty"`
}

type BackupInfo struct {
	Name            string `json:"name"`
	CreatedAt       int64  `json:"created_at"`
	PluginCount     int    `json:"plugin_count"`
	AdminCount      int    `json:"admin_count"`
	HasServerInfo   bool   `json:"has_server_info"`
	HasServerConfig bool   `json:"has_server_config"`
}

func getBackupPath() string {
	return filepath.Join(consts.ManagerDataPath, BackupFileName)
}

func loadBackupConfig() (*BackupConfig, error) {
	data, err := readWholeBackupStorage(false)
	if err != nil {
		return nil, err
	}
	if data == nil {
		return &BackupConfig{}, nil
	}
	return decodeBackupConfig(data)
}

func decodeBackupConfig(data []byte) (*BackupConfig, error) {
	decoder := yaml.NewDecoder(bytes.NewReader(data))
	var document yaml.Node
	if err := decoder.Decode(&document); err != nil {
		return nil, err
	}
	var extra yaml.Node
	if err := decoder.Decode(&extra); err != io.EOF {
		if err != nil {
			return nil, err
		}
		return nil, fmt.Errorf("整服备份存储必须只包含一份 YAML 文档")
	}
	if len(document.Content) == 1 && document.Content[0].Kind == yaml.MappingNode {
		var config BackupConfig
		if err := document.Decode(&config); err != nil {
			return nil, err
		}
		// A sequence can come from a YAML merge key as well as a direct field.
		if config.Backups != nil {
			return &config, nil
		}
		fields := document.Content[0].Content
		for i := 0; i < len(fields); i += 2 {
			if fields[i].Value == "backups" {
				return &config, nil
			}
		}
	}
	return nil, fmt.Errorf("整服备份存储缺少 backups 字段")
}

func saveBackupConfig(config *BackupConfig) error {
	data, err := yaml.Marshal(config)
	if err != nil {
		return err
	}
	return saveBackupStorageFile(BackupFileName, data, backupFileMode)
}

func ListBackups() ([]BackupInfo, error) {
	backupMutex.Lock()
	defer backupMutex.Unlock()

	config, err := loadBackupConfig()
	if err != nil {
		return nil, err
	}

	infos := make([]BackupInfo, 0, len(config.Backups))
	for _, b := range config.Backups {
		adminCount := 0
		if b.Admins != nil {
			adminCount = len(*b.Admins)
		}
		infos = append(infos, BackupInfo{
			Name:            b.Name,
			CreatedAt:       b.CreatedAt,
			PluginCount:     len(b.Plugins),
			AdminCount:      adminCount,
			HasServerInfo:   b.ServerInfo != nil,
			HasServerConfig: b.ServerConfig != nil,
		})
	}
	return infos, nil
}

func GetBackupDetail(name string) (*BackupEntry, error) {
	backupMutex.Lock()
	defer backupMutex.Unlock()

	config, err := loadBackupConfig()
	if err != nil {
		return nil, err
	}

	for _, b := range config.Backups {
		if b.Name == name {
			entry := b
			return &entry, nil
		}
	}
	return nil, fmt.Errorf("未找到备份: %s", name)
}

func GetBackupPluginsDetail(name string) ([]BackupPlugin, error) {
	entry, err := GetBackupDetail(name)
	if err != nil {
		return nil, err
	}
	if len(entry.Plugins) == 0 {
		return []BackupPlugin{}, nil
	}
	// The package may have changed since the backup. Only annotate saved rows.
	store, err := os.OpenRoot(getStorePath())
	if err != nil {
		return entry.Plugins, nil
	}
	defer store.Close()
	for _, plugin := range entry.Plugins {
		for _, cfg := range plugin.Configs {
			addBackupOriginalValues(store, plugin.Name, cfg)
		}
	}
	return entry.Plugins, nil
}

func addBackupOriginalValues(store *os.Root, plugin string, cfg BackupPluginConfig) {
	if len(cfg.Cvars) == 0 {
		return
	}
	for _, original := range backupOriginalValues(store, plugin, cfg.Name) {
		if saved, ok := cfg.Cvars[original.Name]; ok {
			saved.OriginalValue = &original.Value
			cfg.Cvars[original.Name] = saved
		}
	}
}

// Package values are for comparisons only. Both names can come from YAML.
// As in older backups, a readable flat-layout file takes precedence.
func backupOriginalValues(store *os.Root, plugin, file string) []CvarConfig {
	if validatePluginName(plugin) != nil || !validBackupConfigName(file) {
		return nil
	}
	for _, dir := range []string{"", "left4dead2"} {
		p := path.Join(plugin, dir, sourceModConfigDir, file)
		if cfg, _, err := readPluginTextFile(store, p); err == nil {
			return strictPluginCvars(cfg.Content)
		}
	}
	return nil
}

func GetBackupAdminsDetail(name string) ([]BackupAdmin, error) {
	entry, err := GetBackupDetail(name)
	if err != nil {
		return nil, err
	}
	if entry.Admins == nil {
		return []BackupAdmin{}, nil
	}
	return *entry.Admins, nil
}

func GetBackupServerInfoDetail(name string) (*BackupServerInfo, error) {
	entry, err := GetBackupDetail(name)
	if err != nil {
		return nil, err
	}
	return entry.ServerInfo, nil
}

func CreateBackup(name string) error {
	backupMutex.Lock()
	defer backupMutex.Unlock()

	config, err := loadBackupConfig()
	if err != nil {
		return fmt.Errorf("读取备份配置失败: %v", err)
	}

	// Check duplicate name
	for _, b := range config.Backups {
		if b.Name == name {
			return fmt.Errorf("备份名称 %s 已存在", name)
		}
	}

	backupPlugins, err := captureBackupPlugins()
	if err != nil {
		return err
	}

	admins, err := captureAdmins()
	if err != nil {
		return fmt.Errorf("备份管理员列表失败: %w", err)
	}
	serverInfo, err := captureServerInfo()
	if err != nil {
		return fmt.Errorf("备份服务器信息失败: %w", err)
	}

	entry := BackupEntry{
		Name:         name,
		CreatedAt:    time.Now().Unix(),
		Plugins:      backupPlugins,
		Admins:       admins,
		ServerInfo:   serverInfo,
		ServerConfig: captureServerConfig(),
	}

	config.Backups = append(config.Backups, entry)
	return saveBackupConfig(config)
}

type RestoreResult struct {
	Skipped []string `json:"skipped"`
}

func RestoreBackup(name string) (*RestoreResult, error) {
	backupMutex.Lock()
	defer backupMutex.Unlock()

	config, err := loadBackupConfig()
	if err != nil {
		return nil, fmt.Errorf("读取备份配置失败: %v", err)
	}

	var target *BackupEntry
	for _, b := range config.Backups {
		if b.Name == name {
			target = &b
			break
		}
	}

	if target == nil {
		return nil, fmt.Errorf("未找到备份: %s", name)
	}

	if target.Plugins == nil {
		return nil, fmt.Errorf("备份缺少插件清单，已保留当前插件状态")
	}

	// Determine platform plugin
	platformKey := runtime.GOOS
	var platformPlugin string
	if presetData, err := os.ReadFile("preset.yaml"); err == nil {
		var presetCfg PresetConfig
		if err := yaml.Unmarshal(presetData, &presetCfg); err == nil {
			platformPlugin = presetCfg.Platform[platformKey]
		}
	}

	skipped, err := restoreBackupPlugins(target.Plugins, platformPlugin)
	if err != nil {
		return nil, err
	}

	// Restore admin list
	if target.Admins != nil {
		if err := restoreAdminsToFile(*target.Admins); err != nil {
			return nil, fmt.Errorf("恢复管理员列表失败: %w", err)
		}
	}

	// Restore server info
	if target.ServerInfo != nil {
		if err := restoreServerInfoToFiles(target.ServerInfo); err != nil {
			return nil, fmt.Errorf("恢复服务器信息失败: %w", err)
		}
	}

	// Restore server config
	if target.ServerConfig != nil {
		restoreServerConfig(target.ServerConfig)
	}

	return &RestoreResult{Skipped: skipped}, nil
}

func RenameBackup(oldName, newName string) error {
	backupMutex.Lock()
	defer backupMutex.Unlock()

	config, err := loadBackupConfig()
	if err != nil {
		return fmt.Errorf("读取备份配置失败: %v", err)
	}

	// Check new name doesn't exist
	for _, b := range config.Backups {
		if b.Name == newName {
			return fmt.Errorf("备份名称 %s 已存在", newName)
		}
	}

	found := false
	for i, b := range config.Backups {
		if b.Name == oldName {
			config.Backups[i].Name = newName
			found = true
			break
		}
	}

	if !found {
		return fmt.Errorf("未找到备份: %s", oldName)
	}

	return saveBackupConfig(config)
}

func DeleteBackup(name string) error {
	backupMutex.Lock()
	defer backupMutex.Unlock()

	config, err := loadBackupConfig()
	if err != nil {
		return fmt.Errorf("读取备份配置失败: %v", err)
	}

	found := false
	newBackups := make([]BackupEntry, 0, len(config.Backups))
	for _, b := range config.Backups {
		if b.Name == name {
			found = true
			continue
		}
		newBackups = append(newBackups, b)
	}

	if !found {
		return fmt.Errorf("未找到备份: %s", name)
	}

	config.Backups = newBackups
	return saveBackupConfig(config)
}

// Capture all files against the same deployment records. Only top-level
// standard CFGs use the historical difference format. Preset folders and
// other text files retain their complete paths and original contents.
func captureBackupPlugins() ([]BackupPlugin, error) {
	defer acquirePluginOperation()()
	state, err := readPluginState()
	if err != nil || len(state.Enabled) == 0 {
		return nil, err
	}
	store, err := os.OpenRoot(getStorePath())
	if err != nil {
		return nil, err
	}
	defer store.Close()
	slices.SortFunc(state.Enabled, func(a, b PluginConfig) int { return strings.Compare(a.Name, b.Name) })
	var plugins []BackupPlugin
	for _, record := range state.Enabled {
		files, err := discoverPluginConfigs(state, record.Name, true)
		if err != nil {
			return nil, fmt.Errorf("备份插件配置 %s: %w", record.Name, err)
		}
		plugin := BackupPlugin{Name: record.Name, TextConfigs: files.backup}
		for _, file := range files.standard {
			originals := make(map[string]string)
			for _, original := range backupOriginalValues(store, record.Name, file.FileName) {
				originals[original.Name] = original.Value
			}
			cvars := make(map[string]BackupCvar)
			for _, cvar := range file.Cvars {
				baseline, found := originals[cvar.Name]
				if !found && cvar.Default != "" {
					baseline, found = cvar.Default, true
				}
				if found && cvar.Value == baseline {
					continue
				}
				cvars[cvar.Name] = BackupCvar{
					Value: cvar.Value, Default: cvar.Default, Min: cvar.Min, Max: cvar.Max,
					Description: cvar.Description,
				}
			}
			if len(cvars) != 0 {
				plugin.Configs = append(plugin.Configs, BackupPluginConfig{Name: file.FileName, Cvars: cvars})
			}
		}
		plugins = append(plugins, plugin)
	}
	return plugins, nil
}

// captureAdmins records an explicit empty list when the admin file is absent.
// A nil pointer is reserved for older backups that did not capture admins.
func captureAdmins() (*[]BackupAdmin, error) {
	if _, err := os.Stat(getAdminsFilePath()); os.IsNotExist(err) {
		admins := []BackupAdmin{}
		return &admins, nil
	} else if err != nil {
		return nil, err
	}
	admins, err := ParseAdminsSimple()
	if err != nil {
		return nil, err
	}
	result := make([]BackupAdmin, 0, len(admins))
	for _, a := range admins {
		result = append(result, BackupAdmin{
			SteamID: a.SteamID,
			Remark:  a.Remark,
		})
	}
	return &result, nil
}

// captureServerInfo records all three fields, treating absent files as empty.
// Other read errors must not turn unknown content into an empty snapshot.
func captureServerInfo() (*BackupServerInfo, error) {
	info := &BackupServerInfo{}
	for _, file := range []struct {
		path    string
		content *string
	}{
		{filepath.Join(consts.GamePath, "addons", "sourcemod", "configs", "l4d2_hostname.txt"), &info.Hostname},
		{filepath.Join(consts.GamePath, "motd.txt"), &info.Motd},
		{filepath.Join(consts.GamePath, "host.txt"), &info.Host},
	} {
		data, err := os.ReadFile(file.path)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		*file.content = string(data)
	}
	return info, nil
}

// restoreAdminsToFile overwrites the admins_simple.ini file with backed-up admins,
// preserving any header comment lines at the top of the file.
func restoreAdminsToFile(admins []BackupAdmin) error {
	path := getAdminsFilePath()
	content, err := os.ReadFile(path)
	if err != nil && !os.IsNotExist(err) {
		return err
	}

	lines := strings.Split(string(content), "\n")
	// Collect only leading comment/blank lines as the header to preserve
	var headerLines []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "//") {
			headerLines = append(headerLines, line)
		} else {
			break
		}
	}

	var sb strings.Builder
	for _, line := range headerLines {
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	for _, admin := range admins {
		if admin.Remark != "" {
			sb.WriteString(fmt.Sprintf("\"%s\" \"99:z\" // %s\n", admin.SteamID, admin.Remark))
		} else {
			sb.WriteString(fmt.Sprintf("\"%s\" \"99:z\"\n", admin.SteamID))
		}
	}

	return restoreBackupFile(path, []byte(sb.String()))
}

// restoreServerInfoToFiles writes backed-up server info back to the respective files.
func restoreServerInfoToFiles(info *BackupServerInfo) error {
	for _, file := range []struct {
		path    string
		content string
	}{
		{filepath.Join(consts.GamePath, "addons", "sourcemod", "configs", "l4d2_hostname.txt"), info.Hostname},
		{filepath.Join(consts.GamePath, "motd.txt"), info.Motd},
		{filepath.Join(consts.GamePath, "host.txt"), info.Host},
	} {
		if err := restoreBackupFile(file.path, []byte(file.content)); err != nil {
			return err
		}
	}
	return nil
}

func restoreBackupFile(path string, content []byte) error {
	mode := os.FileMode(0644)
	if info, err := os.Stat(path); err == nil {
		mode = info.Mode().Perm()
	} else if !os.IsNotExist(err) {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	return atomicWriteFile(path, content, mode)
}

// captureServerConfig reads the current server.cfg managed fields for backup.
func captureServerConfig() *BackupServerConfig {
	configPath := filepath.Join(consts.GamePath, "cfg", "server.cfg")
	contentBytes, err := os.ReadFile(configPath)
	if err != nil {
		return nil
	}

	cfg := &BackupServerConfig{
		CustomConfig: []string{},
	}
	content := string(contentBytes)
	lines := strings.Split(content, "\n")

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		if trimmed == ServerCustomConfigMarker {
			continue
		}

		if strings.HasPrefix(trimmed, "sv_tags") {
			args := strings.TrimSpace(strings.TrimPrefix(trimmed, "sv_tags"))
			args = strings.Trim(args, "\"")
			if strings.Contains(args, "hidden") {
				cfg.Hidden = true
			}
		} else if strings.HasPrefix(trimmed, "sm_cvar") && strings.Contains(trimmed, "sv_allow_lobby_connect_only") {
			if strings.Contains(trimmed, "\"1\"") {
				cfg.LobbyConnectOnly = true
			}
		}
	}
	cfg.SteamGroup = ExtractServerSteamGroup(content)
	cfg.CustomConfig = ExtractServerCustomConfig(content)

	return cfg
}

// restoreServerConfig writes backed-up server config to server.cfg and tick variants.
func restoreServerConfig(cfg *BackupServerConfig) {
	configPath := filepath.Join(consts.GamePath, "cfg", "server.cfg")
	if err := applyServerConfigToFile(configPath, cfg); err != nil {
		fmt.Printf("Warning: failed to restore server.cfg: %v\n", err)
	}

	syncFiles := []string{"server.cfg.128tick", "server.cfg.100tick", "server.cfg.60tick", "server.cfg.30tick"}
	for _, fname := range syncFiles {
		fpath := filepath.Join(consts.GamePath, "cfg", fname)
		if _, err := os.Stat(fpath); err != nil {
			if !os.IsNotExist(err) {
				fmt.Printf("Warning: failed to inspect %s: %v\n", fname, err)
			}
			continue
		}
		if err := applyServerConfigToFile(fpath, cfg); err != nil {
			fmt.Printf("Warning: failed to restore %s: %v\n", fname, err)
		}
	}
	if err := EnsureGameBanPersistenceConfig(); err != nil {
		fmt.Printf("Warning: failed to restore game ban persistence config: %v\n", err)
	}
}

func applyServerConfigToFile(configPath string, cfg *BackupServerConfig) error {
	return UpdateServerConfigFile(configPath, ServerConfigSettings{
		Hidden:           cfg.Hidden,
		LobbyConnectOnly: cfg.LobbyConnectOnly,
		SteamGroup:       cfg.SteamGroup,
		CustomConfig:     cfg.CustomConfig,
	})
}

func GetBackupServerConfigDetail(name string) (*BackupServerConfig, error) {
	entry, err := GetBackupDetail(name)
	if err != nil {
		return nil, err
	}
	return entry.ServerConfig, nil
}

// ExportBackup exports a single backup entry as YAML bytes.
func ExportBackup(name string) ([]byte, error) {
	entry, err := GetBackupDetail(name)
	if err != nil {
		return nil, err
	}
	data, err := yaml.Marshal(entry)
	if err != nil {
		return nil, fmt.Errorf("序列化备份失败: %v", err)
	}
	return data, nil
}

// ExportAllBackups exports all backup entries as YAML bytes.
func ExportAllBackups() ([]byte, error) {
	backupMutex.Lock()
	defer backupMutex.Unlock()

	config, err := loadBackupConfig()
	if err != nil {
		return nil, err
	}
	data, err := yaml.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("序列化备份失败: %v", err)
	}
	return data, nil
}

// ImportBackup imports backup entries from YAML data. It can handle both
// a single BackupEntry and a BackupConfig (multiple entries).
func ImportBackup(data []byte) (int, error) {
	backupMutex.Lock()
	defer backupMutex.Unlock()

	config, err := loadBackupConfig()
	if err != nil {
		return 0, fmt.Errorf("读取备份配置失败: %v", err)
	}

	existNames := make(map[string]bool)
	for _, b := range config.Backups {
		existNames[b.Name] = true
	}

	// Try parsing as BackupConfig first (multiple entries)
	var multiConfig BackupConfig
	if err := yaml.Unmarshal(data, &multiConfig); err == nil && len(multiConfig.Backups) > 0 {
		added := 0
		for _, entry := range multiConfig.Backups {
			if entry.Name == "" {
				continue
			}
			if entry.Plugins == nil {
				return 0, fmt.Errorf("备份 %s 缺少 plugins 清单", entry.Name)
			}
			origName := entry.Name
			for i := 1; existNames[entry.Name]; i++ {
				entry.Name = fmt.Sprintf("%s(%d)", origName, i)
			}
			existNames[entry.Name] = true
			config.Backups = append(config.Backups, entry)
			added++
		}
		if added > 0 {
			if err := saveBackupConfig(config); err != nil {
				return 0, err
			}
		}
		return added, nil
	}

	// Try parsing as single BackupEntry
	var single BackupEntry
	if err := yaml.Unmarshal(data, &single); err != nil {
		return 0, fmt.Errorf("无法解析备份文件: %v", err)
	}
	if single.Name == "" {
		return 0, fmt.Errorf("备份文件格式无效：缺少名称字段")
	}

	if single.Plugins == nil {
		return 0, fmt.Errorf("备份缺少 plugins 清单")
	}
	origName := single.Name
	for i := 1; existNames[single.Name]; i++ {
		single.Name = fmt.Sprintf("%s(%d)", origName, i)
	}

	config.Backups = append(config.Backups, single)
	if err := saveBackupConfig(config); err != nil {
		return 0, err
	}
	return 1, nil
}
