package logic

import (
	"context"
	"os"
)

// Only a running, unambiguous instance can confirm the current launch flags.
// Keep the command line local to the probe: it may contain passwords.
func consoleProcessEnabled(ctx context.Context, gamePath string) (enabled, known bool) {
	if ctx.Err() != nil {
		return false, false
	}
	game, err := os.Stat(gamePath)
	if err != nil || !game.IsDir() {
		return false, false
	}
	return scanConsoleProcesses(ctx, game)
}

func consoleProcessArgs(argv []string) (enabled, known bool) {
	for i := 1; i < len(argv); i++ {
		switch argv[i] {
		case "-game":
			if known || i+1 == len(argv) || argv[i+1] != "left4dead2" {
				return false, false
			}
			known = true
		case "-condebug":
			enabled = true
		}
	}
	return known && enabled, known
}
