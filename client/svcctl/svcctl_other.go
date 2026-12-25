//go:build !windows

// Package svcctl, client servisini kurar ve yönetir.
package svcctl

import (
	"errors"

	"gecit/client/config"
	"gecit/client/engine"
)

var errNoService = errors.New("servis desteği şimdilik yalnızca Windows'ta; run kullanın")

func DefaultConfig() string { return "/etc/gecit/client.json" }

func RunAsService(string, *config.Config, engine.Options) (bool, error) { return false, nil }
func Install(string, func(string)) error                                { return errNoService }
func Uninstall() error                                                  { return errNoService }
func Start() error                                                      { return errNoService }
func Stop() error                                                       { return errNoService }
func ApplyIfRunning() (bool, error)                                     { return false, nil }
