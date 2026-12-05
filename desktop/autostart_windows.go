package desktop

import (
	"errors"
	"os"

	"github.com/nonlabhq/r3v/internal/version"

	"golang.org/x/sys/windows/registry"
)

const runKey = `Software\Microsoft\Windows\CurrentVersion\Run`

func autostartCommand() (string, error) {
	exe, err := os.Executable()
	if err != nil {
		return "", err
	}
	return `"` + exe + `" ` + backgroundFlag, nil
}

// Autostart reports whether R3V starts when the user signs in to Windows.
func (a *App) Autostart() bool {
	if f := autostartFile(); f != "" {
		_, err := os.Stat(f)
		return err == nil
	}
	k, err := registry.OpenKey(registry.CURRENT_USER, runKey, registry.QUERY_VALUE)
	if err != nil {
		return false
	}
	defer k.Close()
	_, _, err = k.GetStringValue(runValue())
	return err == nil
}

// SetAutostart turns starting R3V at sign-in on or off.
func (a *App) SetAutostart(on bool) error {
	if f := autostartFile(); f != "" {
		if !on {
			if err := os.Remove(f); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		}
		return os.WriteFile(f, nil, 0o644)
	}
	k, _, err := registry.CreateKey(registry.CURRENT_USER, runKey, registry.SET_VALUE)
	if err != nil {
		return err
	}
	defer k.Close()
	if !on {
		if err := k.DeleteValue(runValue()); err != nil && !errors.Is(err, registry.ErrNotExist) {
			return err
		}
		return nil
	}
	cmd, err := autostartCommand()
	if err != nil {
		return err
	}
	return k.SetStringValue(runValue(), cmd)
}

// runValue names the sign-in entry: the app's name, so a build with
// extensions (named for its edition) has its own next to the public app's.
func runValue() string { return version.Name() }
