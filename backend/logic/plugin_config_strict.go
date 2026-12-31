package logic

import (
	"errors"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var ErrInvalidPluginCvar = errors.New("配置项不存在、格式不受支持或值包含非法字符")

// Keep byte offsets in the decoded document, including both quotes when present.
// A missing Default differs from an explicitly empty default in plugin backups.
type pluginConfigAssignment struct {
	name, value        string
	start, end         int
	baseline, min, max *string
	description        string
}

var (
	pluginConfigAssignmentLine = regexp.MustCompile(`^[ \t]*("[a-zA-Z0-9_]+"|[a-zA-Z0-9_]+)[ \t]+("[^"]*"|[^" \t]+)[ \t]*(?://.*)?$`)
	pluginConfigBareValue      = regexp.MustCompile(`^[\pL\pN_.+:/,-]+$`)
)

// This filters out known command syntax for the editor. It cannot establish
// that an arbitrary identifier is a registered, writable CVar on a live server.
func isPluginConfigCommand(name string) bool {
	switch strings.ToLower(name) {
	// The game passes servercfgfile and lservercfgfile to exec.
	case "servercfgfile", "lservercfgfile", "alias", "bind", "bindtoggle", "changelevel", "changelevel2", "echo", "execifexists",
		"kick", "kickid", "map", "quit", "say", "say_team", "sm_cvar", "sm_exec", "sm_reloadadmins",
		"sm_rcon", "toggle", "unbind", "unbindall", "wait", "addip", "banid", "banip", "removeid",
		"removeip", "writeid", "writeip", "connect", "disconnect", "retry", "exit", "restart",
		"kill", "give", "ent_fire", "script", "script_execute", "map_background", "cmd", "cmdlist",
		"help", "find", "status", "plugin_load", "plugin_unload", "plugin_print", "incrementvar",
		"sm_plugins", "sm_map", "sm_kick", "sm_ban", "sm_unban", "sm_say", "sm_csay", "sm_chat",
		"sm_getstructfloat", "sm_getstructint", "sm_getstructstring", "sm_create_adm_tables",
		"sm_setstructfloat", "sm_setstructint", "sm_setstructstring", "sm_update_adm_tables",
		"draw_priority_add", "draw_priority_clear", "reset_static_maps", "static_tank_map",
		"static_witch_map", "sm_weapon", "sm_weapon_attributes_reset", "ss_fast_response":
		return true
	default:
		return isConsoleCmdName(name)
	}
}

func safePluginConfigValue(value string) bool {
	return utf8.ValidString(value) && !strings.ContainsAny(value, "\"\ufffd") &&
		!strings.HasSuffix(value, "\\") && strings.IndexFunc(value, unicode.IsControl) < 0
}

func barePluginConfigValue(value string) bool {
	// An unquoted // without preceding whitespace is ambiguous.
	return !strings.Contains(value, "//") && pluginConfigBareValue.MatchString(value)
}

func (cvar *pluginConfigAssignment) readComments(comments []string) {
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

// parseStrictPluginCvars returns nil if even one non-comment line is unsupported.
// Work on physical lines, preserving all original line endings, including mixed ones.
func parseStrictPluginCvars(content string) []pluginConfigAssignment {
	var result []pluginConfigAssignment
	var comments []string
	seen := make(map[string]bool)
	for offset := 0; offset < len(content); {
		line := content[offset:]
		if end := strings.IndexAny(line, "\r\n"); end >= 0 {
			line = line[:end]
		}
		base := offset
		offset += len(line) + 1
		trimmed := strings.Trim(line, " \t")
		if trimmed == "" {
			continue
		}
		if strings.HasPrefix(trimmed, "//") {
			comments = append(comments, trimmed)
			continue
		}
		match := pluginConfigAssignmentLine.FindStringSubmatchIndex(line)
		if match == nil {
			return nil
		}
		name := strings.Trim(line[match[2]:match[3]], "\"")
		key := strings.ToLower(name)
		if seen[key] || isPluginConfigCommand(key) {
			return nil
		}
		seen[key] = true
		value := line[match[4]:match[5]]
		if value[0] == '"' {
			value = value[1 : len(value)-1]
		} else if !barePluginConfigValue(value) || strings.HasPrefix(line[match[5]:], "//") {
			return nil
		}
		if !safePluginConfigValue(value) {
			return nil
		}
		cvar := pluginConfigAssignment{name: name, value: value, start: base + match[4], end: base + match[5]}
		cvar.readComments(comments)
		result = append(result, cvar)
		comments = nil
	}
	return result
}

func strictPluginCvars(content string) []CvarConfig {
	var result []CvarConfig
	for _, item := range parseStrictPluginCvars(content) {
		cvar := CvarConfig{Name: item.name, Value: item.value, Description: item.description}
		if item.baseline != nil {
			cvar.Default = *item.baseline
		}
		if item.min != nil {
			cvar.Min = *item.min
		}
		if item.max != nil {
			cvar.Max = *item.max
		}
		result = append(result, cvar)
	}
	return result
}

func renderStrictPluginCvars(content string, updates map[string]string) (string, error) {
	items := parseStrictPluginCvars(content)
	if len(items) == 0 {
		return "", ErrInvalidPluginCvar
	}
	var out strings.Builder
	offset, matched := 0, 0
	for _, item := range items {
		value, ok := updates[item.name]
		if !ok {
			continue
		}
		matched++
		if value == item.value {
			continue
		}
		if !safePluginConfigValue(value) {
			return "", ErrInvalidPluginCvar
		}
		out.WriteString(content[offset:item.start])
		if content[item.start] == '"' || !barePluginConfigValue(value) {
			out.WriteString("\"" + value + "\"")
		} else {
			out.WriteString(value)
		}
		offset = item.end
	}
	if matched != len(updates) {
		return "", ErrInvalidPluginCvar
	}
	if offset == 0 {
		return content, nil
	}
	out.WriteString(content[offset:])
	result := out.String()
	if len(parseStrictPluginCvars(result)) != len(items) {
		return "", ErrInvalidPluginCvar
	}
	return result, nil
}
