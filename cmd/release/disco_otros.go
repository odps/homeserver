//go:build !windows

package main

// otroDiscoFisico: aquí no se sabe en qué disco está cada carpeta.
func otroDiscoFisico(_, _ string) bool { return true }
