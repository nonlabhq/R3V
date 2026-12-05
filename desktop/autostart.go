package desktop

import (
	"os"
	"path/filepath"

	"github.com/nonlabhq/r3v/internal/teams"
)

// backgroundFlag starts R3V in the tray without opening the window
// (used when the system starts it at sign-in).
const backgroundFlag = "--background"

// autostartFile keeps the choice in the settings folder when R3V_CONFIG_DIR
// is set (tests, the demo): such a run neither shows this user's own choice
// nor has the system start a test build at sign-in. "" otherwise.
func autostartFile() string {
	if os.Getenv("R3V_CONFIG_DIR") == "" {
		return ""
	}
	return filepath.Join(teams.Dir(), "autostart")
}
