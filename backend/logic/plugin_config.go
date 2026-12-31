package logic

import (
	"errors"
	"fmt"
	"io/fs"
	"l4d2-manager-next/consts"
	"maps"
	"os"
	"path"
	"slices"
	"sort"
	"strings"
)

const sourceModConfigDir = "cfg/sourcemod"
const sharedPluginConfigMessage = "多个已启用插件共用此路径，无法编辑"

type PluginConfigAccess string

const (
	PluginConfigNone      PluginConfigAccess = "none"
	PluginConfigTemporary PluginConfigAccess = "temporary"
	PluginConfigManage    PluginConfigAccess = "manage"
)

// Scope this filter to the editor and backups. The deployment and VPK
// manifests must still include non-editable resources.
func isTextPluginConfig(p string) bool {
	key := normalizeRelPath(p)
	switch path.Ext(key) {
	case ".cfg", ".txt", ".ini", ".json", ".yaml", ".yml":
	default:
		return false
	}
	if clean, err := cleanPluginPath(p); err != nil || clean != p {
		return false
	}
	for _, part := range strings.Split(path.Dir(key), "/") {
		if part == "translations" || part == "gamedata" {
			return false
		}
	}
	if strings.HasPrefix(key, "addons/sourcemod/configs/sourcescramble/") || strings.HasPrefix(key, "addons/stripper/") {
		return false
	}
	switch key {
	case "addoninfo.txt", "gameinfo.txt", "motd.txt", "host.txt", "maplist.txt", "mapcycle.txt", "addons/maplist.txt",
		"cfg/server.cfg", "cfg/autoexec.cfg", "cfg/config.cfg", "cfg/listenserver.cfg", "cfg/banned_user.cfg", "cfg/banned_ip.cfg",
		"cfg/sourcemod/sourcemod.cfg", "cfg/sourcemod/sm_warmode_on.cfg", "cfg/sourcemod/sm_warmode_off.cfg",
		"addons/metamod/metaplugins.ini", "addons/sourcemod/data/left4dhooks.l4d1.cfg",
		"addons/sourcemod/data/left4dhooks.l4d2.cfg", "addons/sourcemod/data/gbk_unicode_map.txt",
		"addons/sourcemod/scripting/l4dd/left4dhooks_changelog.txt":
		return false
	}
	if path.Dir(key) == "addons/sourcemod/configs" {
		switch path.Base(key) {
		case "admins.cfg", "admins_simple.ini", "admin_groups.cfg", "admin_levels.cfg", "admin_overrides.cfg",
			"adminmenu_cfgs.txt", "adminmenu_custom.txt", "adminmenu_grouping.txt", "adminmenu_sorting.txt",
			"banreasons.txt", "core.cfg", "databases.cfg", "languages.cfg", "maplists.cfg", "l4d2_hostname.txt":
			return false
		}
	}
	switch path.Base(key) {
	case "readme.txt", "license.txt", "licence.txt", "copying.txt", "gplv2.txt", "gplv3.txt", "changelog.txt", "说明.txt", "使用说明.txt":
		return false
	}
	return true
}

func sourceModConfigNames(smxBase string) []string {
	names := []string{smxBase + ".cfg"}
	switch {
	case strings.HasPrefix(strings.ToLower(smxBase), "l4d2_"):
		return append(names, "l4d_"+smxBase[5:]+".cfg")
	case strings.HasPrefix(strings.ToLower(smxBase), "l4d_"):
		return append(names, "l4d2_"+smxBase[4:]+".cfg")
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
		case strings.EqualFold(path.Dir(clean), sourceModConfigDir) && strings.EqualFold(path.Ext(clean), ".cfg") && isTextPluginConfig(clean):
			name := path.Base(clean)
			claim := result[name]
			claim.bundled = true
			result[name] = claim
		case strings.EqualFold(path.Dir(clean), SMXPluginRelDir) && strings.EqualFold(path.Ext(clean), ".smx"):
			base := strings.TrimSuffix(path.Base(clean), path.Ext(clean))
			for _, name := range sourceModConfigNames(base) {
				if !isTextPluginConfig(sourceModConfigDir + "/" + name) {
					continue
				}
				claim := result[name]
				claim.smx = append(claim.smx, clean)
				result[name] = claim
			}
		}
	}
	return result
}

// Only the intersection of the installed manifest and the package is
// eligible. A newer package on disk alone cannot claim a live file.
type pluginConfigScope struct {
	kind       string
	deployment string
	files      map[string]string // folded path -> actual spelling
	ems        map[string]string
	generated  map[string][]string // top-level config -> deployed SMX paths
	others     map[string][]string
}

func emsDirectory(p string) string {
	parts := strings.SplitN(p, "/", 3)
	if len(parts) == 3 && strings.EqualFold(parts[0], "ems") {
		return parts[0] + "/" + parts[1]
	}
	return ""
}

func pluginConfigScopeFor(state *pluginState, name string) (*pluginConfigScope, error) {
	return buildPluginConfigScope(state, name, true)
}

func buildPluginConfigScope(state *pluginState, name string, checkShared bool) (*pluginConfigScope, error) {
	if validatePluginName(name) != nil {
		return nil, ErrPluginConfigPath
	}
	var deployed *PluginConfig
	for i := range state.Enabled {
		if state.Enabled[i].Name == name {
			deployed = &state.Enabled[i]
			break
		}
	}
	if deployed == nil {
		return nil, ErrPluginConfigUnavailable
	}
	source, err := openPluginRoot(name)
	if err != nil {
		return nil, ErrPluginConfigUnavailable
	}
	defer source.Close()
	m := state.metadata(name)
	if m == nil || !validPluginType(m.Type) || m.TypeDetectionVersion < pluginTypeDetectionVersion {
		meta, _, err := scanPluginFiles(name, source)
		if err != nil {
			return nil, err
		}
		m = &meta
	}
	s := &pluginConfigScope{
		kind: m.Type, deployment: name + "\x00" + deployed.DeploymentID,
		files: map[string]string{}, ems: map[string]string{},
		generated: map[string][]string{}, others: map[string][]string{},
	}
	if deployed.DeploymentMode == "vpk" {
		s.kind = "nut"
	}
	for _, file := range slices.Concat(deployed.Files, deployed.ConfigFiles) {
		p, err := cleanPluginPath(file)
		if err != nil {
			return nil, ErrPluginConfigPath
		}
		dir := emsDirectory(p)
		editable := isTextPluginConfig(p)
		if !editable && dir == "" {
			continue
		}
		if checkPluginFile(source, p, false) != nil {
			continue
		}
		if editable {
			s.files[normalizeRelPath(p)] = p
		}
		if dir != "" {
			s.ems[normalizeRelPath(dir)] = dir
		}
	}
	for file, claim := range deployedPluginConfigClaims(*deployed) {
		p := sourceModConfigDir + "/" + file
		if _, bundled := s.files[normalizeRelPath(p)]; bundled || claim.bundled {
			continue
		}
		for _, smx := range claim.smx {
			if checkPluginFile(source, smx, false) == nil {
				s.generated[p] = append(s.generated[p], smx)
			}
		}
	}
	if !checkShared && len(s.ems) == 0 {
		return s, nil
	}
	for _, other := range state.Enabled {
		if other.Name == name {
			continue
		}
		claims := map[string]bool{}
		for _, file := range slices.Concat(other.Files, other.ConfigFiles) {
			key := normalizeRelPath(file)
			if dir := emsDirectory(key); dir != "" {
				claims[dir] = true
			}
			if _, ok := s.files[key]; ok {
				claims[key] = true
			}
		}
		for file := range deployedPluginConfigClaims(other) {
			claims[sourceModConfigDir+"/"+strings.ToLower(file)] = true
		}
		for p := range claims {
			s.others[p] = append(s.others[p], other.Name)
		}
	}
	return s, nil
}

func (s *pluginConfigScope) owns(p string) bool {
	if !isTextPluginConfig(p) {
		return false
	}
	if s.files[normalizeRelPath(p)] == p || len(s.generated[p]) > 0 {
		return true
	}
	dir := emsDirectory(p)
	return dir != "" && s.ems[normalizeRelPath(dir)] == dir
}

func (s *pluginConfigScope) sharedBy(p string) []string {
	key := normalizeRelPath(p)
	if dir := emsDirectory(key); dir != "" {
		key = dir
	}
	owners := slices.Clone(s.others[key])
	sort.Strings(owners)
	return owners
}

func (s *pluginConfigScope) available(game *os.Root, p string) bool {
	if !s.owns(p) {
		return false
	}
	sources := s.generated[p]
	for _, smx := range sources {
		if checkPluginFile(game, smx, false) == nil {
			return true
		}
	}
	return len(sources) == 0
}

// A shared EMS directory grants no access to files discovered by guessing
// their names. Only the package's own deployed entries appear in its list.
func (s *pluginConfigScope) canListPath(game *os.Root, p string) bool {
	if !s.available(game, p) {
		return false
	}
	dir := emsDirectory(normalizeRelPath(p))
	return dir == "" || len(s.others[dir]) == 0 || s.files[normalizeRelPath(p)] == p
}

func (s *pluginConfigScope) paths(game *os.Root) ([]string, error) {
	paths := maps.Clone(s.files)
	for p := range s.generated {
		if s.available(game, p) {
			paths[normalizeRelPath(p)] = p
		}
	}
	for key, dir := range s.ems {
		// Never enumerate another plugin's generated EMS files.
		if len(s.others[key]) != 0 {
			continue
		}
		if err := checkPluginFile(game, dir+"/.manager-owned-check", true); err != nil {
			return nil, err
		}
		err := fs.WalkDir(game.FS(), dir, func(p string, d fs.DirEntry, err error) error {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			if err != nil {
				return err
			}
			if d.Type()&os.ModeSymlink != 0 {
				return fmt.Errorf("EMS 配置范围包含符号链接: %s", p)
			}
			if d.IsDir() && (strings.EqualFold(d.Name(), "translations") || strings.EqualFold(d.Name(), "gamedata")) {
				return fs.SkipDir
			}
			if !d.IsDir() && s.owns(p) {
				k := normalizeRelPath(p)
				if prev, ok := paths[k]; ok && prev != p {
					return ErrPluginConfigPath
				}
				paths[k] = p
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	list := make([]string, 0, len(paths))
	for _, p := range paths {
		list = append(list, p)
	}
	sort.Strings(list)
	return list, nil
}

func (s *pluginConfigScope) cvars(c PluginTextConfig) []CvarConfig {
	key := normalizeRelPath(c.Path)
	if s.kind == "nut" || !strings.HasPrefix(key, sourceModConfigDir+"/") || path.Ext(key) != ".cfg" {
		return nil
	}
	return strictPluginCvars(c.Content)
}

func pluginKeyValueFile(c PluginTextConfig, vars []CvarConfig) PluginConfigFile {
	name := c.Path[len(sourceModConfigDir)+1:]
	return PluginConfigFile{
		FileName: name, Path: c.Path, Revision: c.Revision, Cvars: vars,
		Executable: strings.HasPrefix(c.Path, sourceModConfigDir+"/") && executablePluginConfigName(name),
	}
}

func pluginConfigGroup(p string) int {
	switch strings.ToLower(path.Ext(p)) {
	case ".cfg":
		return 0
	case ".txt":
		return 2
	default:
		return 1
	}
}

type pluginConfigList struct {
	standard []PluginConfigFile
	text     []PluginTextFile
	backup   []PluginTextBackup
}

func discoverPluginConfigs(state *pluginState, name string, backup bool) (pluginConfigList, error) {
	return collectPluginConfigs(state, name, "", backup)
}

func collectPluginConfigs(state *pluginState, name, target string, backup bool) (pluginConfigList, error) {
	result := pluginConfigList{standard: []PluginConfigFile{}, text: []PluginTextFile{}}
	s, err := pluginConfigScopeFor(state, name)
	if err != nil {
		return result, err
	}
	game, err := os.OpenRoot(consts.GamePath)
	if err != nil {
		return result, err
	}
	defer game.Close()
	var paths []string
	if target == "" {
		paths, err = s.paths(game)
		if err != nil {
			return result, err
		}
	} else {
		// Reload only the selected file, including after a mode change.
		if !s.canListPath(game, target) {
			return result, ErrPluginConfigPath
		}
		paths = []string{target}
	}
	for _, p := range paths {
		if shared := s.sharedBy(p); len(shared) > 0 {
			if checkPluginFile(game, p, false) == nil {
				result.text = append(result.text, PluginTextFile{Path: p, SharedBy: shared, Error: sharedPluginConfigMessage})
			}
			continue
		}
		c, _, err := readPluginTextFile(game, p)
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			if backup {
				return result, fmt.Errorf("备份配置 %s: %w", p, err)
			}
			continue
		}
		if !backup {
			c.Revision = s.editorRevision(c)
		}
		vars := s.cvars(c)
		if len(vars) > 0 && (!backup || strings.EqualFold(path.Dir(p), sourceModConfigDir)) {
			result.standard = append(result.standard, pluginKeyValueFile(c, vars))
		} else if backup {
			result.backup = append(result.backup, PluginTextBackup{Path: p, Content: c.Content, Encoding: c.Encoding, BOM: c.BOM, Newline: c.Newline})
		} else {
			result.text = append(result.text, c.PluginTextFile)
		}
	}
	sort.SliceStable(result.text, func(i, j int) bool {
		return pluginConfigGroup(result.text[i].Path) < pluginConfigGroup(result.text[j].Path)
	})
	return result, nil
}

func ListPluginConfigFiles(name, target string) ([]PluginConfigFile, []PluginTextFile, error) {
	defer acquirePluginOperation()()
	state, err := readPluginState()
	if err != nil {
		return nil, nil, err
	}
	files, err := collectPluginConfigs(state, name, target, false)
	return files.standard, files.text, err
}

func GetPluginConfigs(name string) ([]PluginConfigFile, error) {
	files, _, err := ListPluginConfigFiles(name, "")
	return files, err
}

func (access PluginConfigAccess) KeyValues(name, target string) ([]PluginConfigFile, error) {
	if access == PluginConfigManage {
		files, _, err := ListPluginConfigFiles(name, target)
		return files, err
	}
	if access != PluginConfigTemporary {
		return nil, ErrPluginConfigPath
	}
	defer acquirePluginOperation()()
	state, err := readPluginState()
	if err != nil {
		return nil, err
	}
	return temporaryPluginConfigs(state, name, target, false)
}

// Preserve the original case-sensitive guest candidates. The broader admin
// discovery rules must not grant access via a new extension or prefix alias.
func (s *pluginConfigScope) temporaryCandidate(game *os.Root, p string) bool {
	if path.Dir(p) != sourceModConfigDir || path.Ext(p) != ".cfg" || !isTextPluginConfig(p) || len(s.sharedBy(p)) != 0 {
		return false
	}
	if s.files[normalizeRelPath(p)] == p {
		return true
	}
	for _, smx := range s.generated[p] {
		if path.Dir(smx) != SMXPluginRelDir || path.Ext(smx) != ".smx" {
			continue
		}
		base := strings.TrimSuffix(path.Base(smx), ".smx")
		if path.Base(p) != base+".cfg" && !strings.HasPrefix(base, "l4d2_") && !strings.HasPrefix(base, "l4d_") {
			continue
		}
		if checkPluginFile(game, smx, false) == nil {
			return true
		}
	}
	return false
}

// The guest entry and editor use the same candidates. Never walk EMS or load
// unrelated text files, and stop at the first eligible CFG for the plugin list.
func temporaryPluginConfigs(state *pluginState, name, target string, firstOnly bool) ([]PluginConfigFile, error) {
	s, err := pluginConfigScopeFor(state, name)
	if err != nil || s.kind == "nut" {
		return nil, ErrPluginConfigPath
	}
	game, err := os.OpenRoot(consts.GamePath)
	if err != nil {
		return nil, err
	}
	defer game.Close()
	var result []PluginConfigFile
	add := func(p string) {
		if !s.temporaryCandidate(game, p) {
			return
		}
		c, _, err := readPluginTextFile(game, p)
		if err != nil {
			return
		}
		if vars := s.cvars(c); len(vars) > 0 {
			c.Revision = s.editorRevision(c)
			file := pluginKeyValueFile(c, vars)
			file.Executable = false
			result = append(result, file)
		}
	}
	if target != "" {
		add(target)
	} else {
		for _, p := range s.files {
			add(p)
			if firstOnly && len(result) > 0 {
				return result, nil
			}
		}
		for p := range s.generated {
			add(p)
			if firstOnly && len(result) > 0 {
				return result, nil
			}
		}
	}
	if len(result) == 0 {
		return nil, ErrPluginConfigPath
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Path < result[j].Path })
	return result, nil
}

func ListPluginTextConfigs(name string) ([]PluginTextFile, error) {
	_, files, err := ListPluginConfigFiles(name, "")
	return files, err
}

// The plugin list only needs the first readable candidate.
func pluginHasConfig(state *pluginState, name string) bool {
	s, err := buildPluginConfigScope(state, name, false)
	if err != nil {
		return false
	}
	game, err := os.OpenRoot(consts.GamePath)
	if err != nil {
		return false
	}
	defer game.Close()
	paths, err := s.paths(game)
	if err != nil {
		return false
	}
	for _, p := range paths {
		if _, _, err := readPluginTextFile(game, p); err == nil {
			return true
		}
	}
	return false
}
