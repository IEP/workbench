//go:build !unix

package config

import "io/fs"

// checkOwner has nothing to check where file modes don't carry ownership.
func checkOwner(string, fs.FileInfo) error { return nil }
