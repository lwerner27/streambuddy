package main

import (
	"bytes"
	"image/png"
	"testing"
)

func TestBuildTrayIconPNG(t *testing.T) {
	idle := buildTrayIconPNG(false)
	live := buildTrayIconPNG(true)

	if len(idle) == 0 || len(live) == 0 {
		t.Fatalf("expected non-empty PNG bytes")
	}
	if bytes.Equal(idle, live) {
		t.Fatalf("expected idle and live tray icons to differ")
	}

	for name, data := range map[string][]byte{"idle": idle, "live": live} {
		cfg, err := png.DecodeConfig(bytes.NewReader(data))
		if err != nil {
			t.Fatalf("%s png decode config: %v", name, err)
		}
		if cfg.Width != 32 || cfg.Height != 32 {
			t.Fatalf("%s expected 32x32 icon, got %dx%d", name, cfg.Width, cfg.Height)
		}
	}
}
