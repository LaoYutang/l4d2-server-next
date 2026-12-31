package logic

import (
	"fmt"
	"os"
	"regexp"
	"strings"
)

type CvarConfig struct {
	Name        string `json:"name"`
	Value       string `json:"value"`
	Default     string `json:"default"`
	Min         string `json:"min"`
	Max         string `json:"max"`
	Description string `json:"description"`
}

type PluginConfigFile struct {
	FileName   string       `json:"file_name"`
	Path       string       `json:"path"`
	Revision   string       `json:"revision"`
	Executable bool         `json:"executable"`
	Cvars      []CvarConfig `json:"cvars"`
}

// The built-in preset installer may append missing keys. Never use its
// permissive matcher in the editor or when applying imported backups.
var cvarRegex = regexp.MustCompile(`^"?([a-zA-Z0-9_]+)"?\s+"?([^"]*)"?`)

// Console command names that should never be treated as cvar names.
// These are SourceMod/Source engine commands that appear in script cfg files
// (e.g. sm_warmode_*.cfg) but are not cvar definitions.
var consoleCmdNames = map[string]bool{
	"sm":   true,
	"exec": true,
	"meta": true,
	"rcon": true,
}

// isConsoleCmdName returns true if the extracted cvar name is actually a console command.
func isConsoleCmdName(name string) bool {
	return consoleCmdNames[strings.ToLower(name)]
}

// Regex to extract meta from comments
var defaultRegex = regexp.MustCompile(`(?i)^\s*//\s*Default:\s*"(.*)"`)
var minRegex = regexp.MustCompile(`(?i)^\s*//\s*Minimum:\s*"(.*)"`)
var maxRegex = regexp.MustCompile(`(?i)^\s*//\s*Maximum:\s*"(.*)"`)

func UpdateOrCreateSourceModConfig(path string, updates map[string]string) error {
	// Read file if exists
	var lines []string
	if _, err := os.Stat(path); err == nil {
		content, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		lines = strings.Split(string(content), "\n")
	}

	var newLines []string
	updatedKeys := make(map[string]bool)

	for _, line := range lines {
		trimmed := strings.TrimSpace(line)

		// If line is a cvar definition
		matches := cvarRegex.FindStringSubmatch(trimmed)
		if len(matches) == 3 && !strings.HasPrefix(trimmed, "//") {
			name := matches[1]
			// Check if we have an update for this cvar
			if newValue, ok := updates[name]; ok {
				newLines = append(newLines, fmt.Sprintf(`%s "%s"`, name, newValue))
				updatedKeys[name] = true
			} else {
				newLines = append(newLines, line)
			}
		} else {
			newLines = append(newLines, line)
		}
	}

	// Append missing keys
	for key, value := range updates {
		if !updatedKeys[key] {
			newLines = append(newLines, fmt.Sprintf(`%s "%s"`, key, value))
		}
	}

	output := strings.Join(newLines, "\n")
	return os.WriteFile(path, []byte(output), 0644)
}
