package main

import (
	"homeserver/apps/agenda"
	"homeserver/apps/asistente"
	"homeserver/apps/cartera"
	"homeserver/apps/casa"
	"homeserver/apps/coche"
	"homeserver/apps/compra"
	"homeserver/apps/entreno"
	"homeserver/apps/gastos"
	"homeserver/apps/habitos"
	"homeserver/apps/hilo"
	"homeserver/apps/hola"
	"homeserver/apps/leer"
	"homeserver/apps/libros"
	"homeserver/apps/noticias"
	"homeserver/apps/papeles"
	"homeserver/apps/series"
	"homeserver/platform/app"
)

// apps son las que lleva este binario, por su nombre: el de su carpeta en apps/, el de
// su schema y el de deploy/apps.json. Un import y una línea por app, en orden
// alfabético.
var apps = map[string]func() app.App{
	"agenda":    agenda.Spec,
	"asistente": asistente.Spec,
	"cartera":   cartera.Spec,
	"casa":      casa.Spec,
	"coche":     coche.Spec,
	"compra":    compra.Spec,
	"entreno":   entreno.Spec,
	"gastos":    gastos.Spec,
	"habitos":   habitos.Spec,
	"hilo":      hilo.Spec,
	"hola":      hola.Spec,
	"leer":      leer.Spec,
	"libros":    libros.Spec,
	"noticias":  noticias.Spec,
	"papeles":   papeles.Spec,
	"series":    series.Spec,
}
