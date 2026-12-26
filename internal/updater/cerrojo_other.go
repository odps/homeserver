//go:build !unix

package updater

import "math"

// Fuera de Unix el updater solo se compila para desarrollar: ni cerrojo ni disco.
func cierra(string) (suelta func(), ok bool, err error) { return func() {}, true, nil }

func discoLibre(string) (int64, error) { return math.MaxInt64, nil }

func sincroniza() {}
