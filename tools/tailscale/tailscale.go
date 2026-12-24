// Package tailscale fija la versión de Tailscale que se compila para el móvil
// (deploy/build.sh). Va en un módulo aparte del resto: así go.sum comprueba lo que
// se descarga, Dependabot avisa de versiones nuevas y CI le pasa govulncheck
// (vulncheck.sh), sin mezclar sus dependencias con las de las apps.
//
// Los binarios son los de las líneas «tool» de go.mod. La importación de abajo
// solo está para que tailscale.com sea una dependencia directa, que son las que
// Dependabot actualiza.
//
// Para cambiar de versión, desde esta carpeta:
//
//	go get tailscale.com@vX.Y.Z && go mod tidy && bash vulncheck.sh
//
// El updater reinicia tailscaled si su binario cambia, y eso corta unos segundos
// el acceso público.
package tailscale

import _ "tailscale.com/version"
