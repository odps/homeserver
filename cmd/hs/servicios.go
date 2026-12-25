package main

import (
	"homeserver/internal/gateway"
	"homeserver/internal/netwatch"
	"homeserver/internal/updater"
)

// services son los programas del móvil que no son apps (la pasarela, el updater…), por
// su nombre. Reciben los argumentos sin el nombre del programa y devuelven el código de
// salida.
var services = map[string]func(args []string) int{
	"gateway":  gateway.Main,
	"netwatch": netwatch.Main,
	"updater":  updater.Main,
}
