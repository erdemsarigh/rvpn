//go:build !windows

package config

import "os"

func restrictFile(p string) error { return os.Chmod(p, 0o600) }
