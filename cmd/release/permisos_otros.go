//go:build !windows

package main

import "os"

// soloEstaCuenta deja dir solo para quien ejecuta esto.
func soloEstaCuenta(dir string) error { return os.Chmod(dir, 0o700) }
