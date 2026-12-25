package main

import (
	"homeserver/apps/gastos"
	"homeserver/apps/hola"
	"homeserver/platform/app"
)

// apps son las que lleva este binario, por su nombre: el de su carpeta en apps/, el de
// su schema y el de deploy/apps.json. Un import y una línea por app, en orden
// alfabético.
var apps = map[string]func() app.App{
	"gastos": gastos.Spec,
	"hola":   hola.Spec,
}
