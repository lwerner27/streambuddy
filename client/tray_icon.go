package main

import _ "embed"

//go:embed build/tray-idle.png
var trayIconIdlePNG []byte

//go:embed build/tray-live.png
var trayIconLivePNG []byte

// buildTrayIconPNG returns the embedded 32x32 RGBA PNG for the Windows notification tray.
func buildTrayIconPNG(streaming bool) []byte {
	if streaming {
		return trayIconLivePNG
	}
	return trayIconIdlePNG
}
