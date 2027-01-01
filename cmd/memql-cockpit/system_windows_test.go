package main

import (
	"fmt"
	"os"
	"strings"
	"testing"

	"golang.org/x/sys/windows/registry"
)

// The window after a restart is written where Windows looks for it, and goes with
// the connection it is for.
func TestWhatOpensAfterARestart(t *testing.T) {
	onceAtLogin = fmt.Sprintf(`Software\memql-cockpit-test-%d`, os.Getpid())
	t.Cleanup(func() { _ = registry.DeleteKey(registry.CURRENT_USER, onceAtLogin) })
	opens := func() string {
		key, err := registry.OpenKey(registry.CURRENT_USER, onceAtLogin, registry.QUERY_VALUE)
		if err != nil {
			t.Fatal(err)
		}
		defer key.Close()
		command, _, _ := key.GetStringValue("MemQL Cockpit")
		return command
	}
	const program, origin = `C:\Users\Jo O'Baker\.memql-cockpit\bin\memql-cockpit.exe`, "https://os.example.test:8443"
	const quoted = `C:\Users\Jo O''Baker\.memql-cockpit\bin\memql-cockpit.exe`
	if err := nextWindow(program, origin, false); err != nil || opens() != "" {
		t.Error("there is none yet:", err, opens())
	}
	if err := nextWindow(program, origin, true); err != nil || !strings.HasPrefix(opens(), "powershell.exe ") || !strings.HasSuffix(opens(), ` -NoExit -Command "& '`+quoted+`' connect `+origin+` --yes"`) {
		t.Error(err, opens())
	}
	if err := nextWindow(program, "https://os.example.test", false); err != nil || opens() == "" {
		t.Error("another one's is gone:", err)
	}
	if err := nextWindow(program, origin, true, "--no-models"); err != nil || !strings.HasSuffix(opens(), ` connect `+origin+` --yes --no-models"`) {
		t.Error(err, opens())
	}
	if err := nextWindow(program, origin, false); err != nil || opens() != "" {
		t.Error("it stays:", err, opens())
	}
}
