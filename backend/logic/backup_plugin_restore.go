package logic

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"maps"
	"os"
	"path"
	"slices"
	"strings"
)

func validBackupConfigName(file string) bool {
	return !strings.ContainsAny(file, "/\\") && strings.EqualFold(path.Ext(file), ".cfg") &&
		isTextPluginConfig(sourceModConfigDir+"/"+file)
}

// Restore the requested set, retaining existing deployments in the backup.
// File changes and the new enablement records either succeed together or roll
// back together. No plugin load, exec or other runtime command is involved.
func restoreBackupPlugins(plugins []BackupPlugin, platform string) ([]string, error) {
	release, err := beginPluginMutation()
	if err != nil {
		return nil, err
	}
	defer release()
	var skipped []string
	err = withPluginFileTransaction(func(state *pluginState, tx *pluginFileTransaction) error {
		enabled := make(map[string]bool)
		wanted := make(map[string]bool)
		for _, p := range state.Enabled {
			enabled[p.Name] = true
		}

		// Include current owners in the preflight, even those scheduled for
		// removal. An ambiguous backup must not displace an existing owner.
		projected := *state
		projected.Enabled = slices.Clone(state.Enabled)
		projected.Metadata = slices.Clone(state.Metadata)
		var targets []BackupPlugin
		for _, p := range plugins {
			if validatePluginName(p.Name) != nil || wanted[p.Name] {
				return ErrPluginConfigPath
			}
			wanted[p.Name] = true
			m, files, err := scanPlugin(p.Name)
			if errors.Is(err, os.ErrNotExist) {
				skipped = append(skipped, p.Name)
				continue
			}
			if err != nil {
				return err
			}
			projected.setMetadata(m)
			if !enabled[p.Name] {
				record := PluginConfig{Name: p.Name, Files: files}
				if m.Type == "nut" {
					record.DeploymentMode = "vpk"
					record.Files = nil
					for _, file := range files {
						if isLooseNUTFile(file) {
							record.ConfigFiles = append(record.ConfigFiles, file)
						}
					}
				}
				projected.Enabled = append(projected.Enabled, record)
			}
			targets = append(targets, p)
		}
		if len(plugins) > 0 && len(targets) == 0 {
			return nil
		}
		writes, err := planBackupConfigRestore(&projected, tx, targets, enabled)
		if err != nil {
			return err
		}

		changed := false
		for _, current := range slices.Clone(state.Enabled) {
			if !wanted[current.Name] {
				if err := undeployPluginFiles(state, tx, current.Name); err != nil {
					return fmt.Errorf("禁用插件 %s: %w", current.Name, err)
				}
				changed = true
			}
		}
		// Preserve the backup order, except for the platform which goes first.
		for _, first := range []bool{true, false} {
			for _, p := range targets {
				if enabled[p.Name] || (p.Name == platform) != first {
					continue
				}
				if err := deployPluginFiles(state, tx, p.Name); err != nil {
					return fmt.Errorf("启用插件 %s: %w", p.Name, err)
				}
				changed = true
			}
		}
		for _, write := range writes {
			current, _, err := readPluginTextFile(tx.root, write.path)
			if (err != nil && !errors.Is(err, os.ErrNotExist)) || current.Revision != write.revision {
				return fmt.Errorf("%s: %w", write.path, ErrPluginConfigConflict)
			}
			if err := tx.remember(write.path); err != nil {
				return err
			}
			if err := atomicPluginTextWrite(tx.root, write.path, write.content, write.mode); err != nil {
				return err
			}
		}
		if changed {
			return state.save()
		}
		return nil
	})
	return skipped, err
}

func planBackupConfigRestore(state *pluginState, tx *pluginFileTransaction, plugins []BackupPlugin, enabled map[string]bool) ([]pluginConfigBackupWrite, error) {
	game := tx.root
	tx.sharedConfigs = make(map[string]bool)
	seen := make(map[string]bool)
	var writes []pluginConfigBackupWrite
	for _, p := range plugins {
		scope, err := pluginConfigScopeFor(state, p.Name)
		if err != nil {
			return nil, err
		}
		// Shared paths are absent from new snapshots. Deployment itself must
		// not overwrite or delete them when reconciling plugin membership.
		for key := range scope.files {
			if len(scope.others[key]) != 0 {
				tx.sharedConfigs[key] = true
			}
		}
		for file := range scope.generated {
			if len(scope.sharedBy(file)) != 0 {
				tx.sharedConfigs[normalizeRelPath(file)] = true
			}
		}
		for key := range scope.ems {
			if len(scope.others[key]) != 0 {
				tx.sharedConfigs[key] = true
			}
		}
		root := game
		if !enabled[p.Name] {
			root, err = openPluginRoot(p.Name)
			if err != nil {
				return nil, err
			}
		}
		files, err := planBackupPluginFiles(scope, game, root, p, seen)
		if root != game {
			root.Close()
		}
		if err != nil {
			return nil, fmt.Errorf("还原插件配置 %s: %w", p.Name, err)
		}
		writes = append(writes, files...)
	}
	return writes, nil
}

func planBackupPluginFiles(scope *pluginConfigScope, game, source *os.Root, plugin BackupPlugin, seen map[string]bool) ([]pluginConfigBackupWrite, error) {
	var writes []pluginConfigBackupWrite
	plan := func(p string, cfg *BackupPluginConfig, text *PluginTextBackup) error {
		key := normalizeRelPath(p)
		if seen[key] || !scope.available(source, p) || len(scope.sharedBy(p)) > 0 {
			return ErrPluginConfigPath
		}
		seen[key] = true
		if err := checkPluginFile(game, p, true); err != nil {
			return err
		}
		// A new loose deployment installs package defaults before applying
		// differences. VPK deployments preserve existing loose NUT files.
		root := game
		_, bundled := scope.files[key]
		if bundled && source != game {
			_, statErr := game.Lstat(p)
			if scope.kind != "nut" || errors.Is(statErr, os.ErrNotExist) {
				root = source
			}
		}
		current, mode, err := readPluginTextFile(root, p)
		missing := errors.Is(err, os.ErrNotExist)
		if missing {
			mode = 0644
		} else if err != nil {
			return err
		}
		var raw []byte
		if cfg != nil {
			if scope.kind == "nut" {
				return ErrPluginConfigPath
			}
			if missing {
				if len(scope.generated[p]) == 0 {
					return ErrPluginConfigPath
				}
				raw, err = buildMissingBackupCFG(*cfg)
			} else {
				updates := make(map[string]string, len(cfg.Cvars))
				for name, item := range cfg.Cvars {
					updates[name] = item.Value
				}
				raw, err = renderPluginConfigFile(current, updates)
			}
		} else {
			// Neither an imported text entry nor a stale special CFG can
			// override an existing standard top-level CFG.
			if missing && len(scope.generated[p]) > 0 {
				return ErrPluginConfigPath
			}
			backup := PluginTextConfig{PluginTextFile: PluginTextFile{Path: p}, Content: text.Content}
			standard := len(scope.cvars(backup)) > 0
			if (standard && strings.EqualFold(path.Dir(p), sourceModConfigDir)) ||
				(!missing && standard != (len(scope.cvars(current)) > 0)) {
				return ErrPluginConfigPath
			}
			raw, err = encodePluginText(text.Content, text.Encoding, text.Newline, text.BOM)
		}
		if err != nil {
			return err
		}
		if !missing && current.Revision == fmt.Sprintf("%x", sha256.Sum256(raw)) {
			return nil
		}
		writes = append(writes, pluginConfigBackupWrite{path: p, mode: mode, content: raw, revision: current.Revision})
		return nil
	}
	for _, cfg := range plugin.Configs {
		if !validBackupConfigName(cfg.Name) {
			return nil, ErrPluginConfigPath
		}
		p := sourceModConfigDir + "/" + cfg.Name
		if bundled, ok := scope.files[normalizeRelPath(p)]; ok && path.Base(bundled) == cfg.Name {
			p = bundled
		}
		if err := plan(p, &cfg, nil); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
	}
	for _, text := range plugin.TextConfigs {
		if err := plan(text.Path, nil, &text); err != nil {
			return nil, fmt.Errorf("%s: %w", text.Path, err)
		}
	}
	return writes, nil
}

// Legacy snapshots can predate the first launch of an SMX at the destination.
// Only recreate claimed generated files, with one validated assignment per key.
func buildMissingBackupCFG(cfg BackupPluginConfig) ([]byte, error) {
	var out strings.Builder
	for _, name := range slices.Sorted(maps.Keys(cfg.Cvars)) {
		c := cfg.Cvars[name]
		if !safePluginConfigValue(c.Value) || strings.ContainsAny(c.Default+c.Min+c.Max, "\r\n") {
			return nil, ErrPluginConfigNotEditable
		}
		for _, line := range strings.FieldsFunc(c.Description, func(r rune) bool { return r == '\n' || r == '\r' }) {
			fmt.Fprintf(&out, "// %s\n", line)
		}
		if c.Default != "" {
			fmt.Fprintf(&out, "// Default: \"%s\"\n", c.Default)
		}
		if c.Min != "" {
			fmt.Fprintf(&out, "// Minimum: \"%s\"\n", c.Min)
		}
		if c.Max != "" {
			fmt.Fprintf(&out, "// Maximum: \"%s\"\n", c.Max)
		}
		fmt.Fprintf(&out, "%s \"%s\"\n", name, c.Value)
	}
	parsed := strictPluginCvars(out.String())
	if len(parsed) == 0 || len(parsed) != len(cfg.Cvars) {
		return nil, ErrPluginConfigNotEditable
	}
	for _, item := range parsed {
		if value, ok := cfg.Cvars[item.Name]; !ok || item.Value != value.Value {
			return nil, ErrPluginConfigNotEditable
		}
	}
	return encodePluginTextExact(out.String(), "utf-8", false)
}
