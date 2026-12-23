//go:build !windows

package main

type trayController struct{}

func newTrayController(_ *App) *trayController {
	return &trayController{}
}

func (t *trayController) Enabled() bool { return false }

func (t *trayController) Start() {}

func (t *trayController) Update(_ TrayState, _ bool) {}

func (t *trayController) Stop() {}
