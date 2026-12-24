// Package version guarda la versión del binario, inyectada al compilar con
// -ldflags "-X homeserver/platform/version.Version=<tag>".
package version

var Version = "dev"

// UserAgent es como se presentan las apps ante los servicios de fuera: dice lo
// que es (un cliente automático personal) sin decir de quién. Es el mismo para
// todas, sin URL, nombre ni dominio, y nunca imita a un navegador. En ASCII,
// porque va en una cabecera HTTP.
const UserAgent = "homeserver-personal/1.0 (cliente automatico personal)"
