package desktop

import (
	"encoding/xml"
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// Autostart reports whether R3V starts when the user signs in to macOS.
func (a *App) Autostart() bool {
	f := autostartFile()
	if f == "" {
		var err error
		if f, err = launchAgentFile(); err != nil {
			return false
		}
	}
	_, err := os.Stat(f)
	return err == nil
}

// SetAutostart turns starting R3V at sign-in on or off: a launch agent of
// this user's (~/Library/LaunchAgents), which macOS reads at sign-in.
func (a *App) SetAutostart(on bool) error {
	f, content := autostartFile(), []byte(nil)
	if f == "" {
		var err error
		if f, err = launchAgentFile(); err != nil {
			return err
		}
		if on {
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			content = launchAgent(instanceID(), exe)
		}
	}
	if !on {
		if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
		return err
	}
	return os.WriteFile(f, content, 0o644)
}

// launchAgentFile is named for the app (instanceID), so a build with
// extensions has its own next to the public app's.
func launchAgentFile() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, "Library", "LaunchAgents", instanceID()+".plist"), nil
}

// launchAgent is the property list that starts exe in the tray at sign-in.
func launchAgent(label, exe string) []byte {
	esc := func(s string) string {
		var b strings.Builder
		xml.EscapeText(&b, []byte(s))
		return b.String()
	}
	return []byte(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	<string>` + esc(label) + `</string>
	<key>ProgramArguments</key>
	<array>
		<string>` + esc(exe) + `</string>
		<string>` + backgroundFlag + `</string>
	</array>
	<key>RunAtLoad</key>
	<true/>
	<key>ProcessType</key>
	<string>Interactive</string>
</dict>
</plist>
`)
}
