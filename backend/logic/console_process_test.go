package logic

import (
	"context"
	"testing"
)

func TestConsoleProcessArgs(t *testing.T) {
	for _, tc := range []struct {
		name           string
		argv           []string
		enabled, known bool
	}{
		{"enabled", []string{"./srcds_linux", "-game", "left4dead2", "-condebug", "+hostport", "27015"}, true, true},
		{"before game", []string{"srcds.exe", "-condebug", "-game", "left4dead2"}, true, true},
		{"disabled", []string{"srcds.exe", "-game", "left4dead2"}, false, true},
		{"partial match", []string{"srcds.exe", "-game", "left4dead2", "-condebug-old", "+hostname", "foo -condebug bar"}, false, true},
		{"wrong game", []string{"srcds.exe", "-game", "left4dead", "-condebug"}, false, false},
		{"missing game", []string{"srcds.exe", "-condebug"}, false, false},
		{"incomplete", []string{"srcds.exe", "-condebug", "-game"}, false, false},
		{"ambiguous", []string{"srcds.exe", "-game", "left4dead2", "-condebug", "-game", "other"}, false, false},
		{"unavailable", nil, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enabled, known := consoleProcessArgs(tc.argv)
			if enabled != tc.enabled || known != tc.known {
				t.Fatalf("got (%t, %t), want (%t, %t)", enabled, known, tc.enabled, tc.known)
			}
		})
	}
}

func TestConsoleProcessCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if enabled, known := consoleProcessEnabled(ctx, t.TempDir()); enabled || known {
		t.Fatal("a cancelled probe must return unknown")
	}
}
