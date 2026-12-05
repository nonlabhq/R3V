package desktop

import _ "embed"

// The menu bar's icon: the app icon at the bar's size (22 points, twice
// the pixels).
//
//go:embed build/darwin/tray.png
var trayIcon []byte
