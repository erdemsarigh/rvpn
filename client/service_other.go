//go:build !windows

package main

import (
	"errors"

	"gecit/client/config"
	"gecit/client/engine"
)

var errNoService = errors.New("servis desteği şimdilik yalnızca Windows'ta; run kullanın")

func defaultConfig() string { return "/etc/gecit/client.json" }
func runAsService(string, *config.Config, engine.Options) (bool, error) {
	return false, nil
}
func installService(string) error { return errNoService }
func uninstallService() error     { return errNoService }
func startService() error         { return errNoService }
func stopService() error          { return errNoService }
func applyIfRunning() error       { return nil }
