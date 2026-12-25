#!/data/data/com.termux/files/usr/bin/sh
# Prepara Termux para homeserver. Se ejecuta una vez en el móvil y es seguro
# repetirlo: no pisa datos ni contraseñas existentes.
#
#   sh bootstrap.sh <owner/repo>
#
# Deja: PostgreSQL 18 como servicio runit con la base "homeserver", el servicio
# homeserver-updater y el arranque de runit en ~/.termux/boot.
set -eu

# Claves públicas con las que se firman las releases, separadas por un espacio: las
# mismas que lleva el updater en platform/firma/claves.go (un test lo comprueba). Con
# alguna, no se instala una versión sin su firma. Vacío: todavía no se exige.
claves="pvpkaYdaP175NZ/NuVhFJ79hkybGc0O8VaZoKYhD6c8= Usl+wFR3Oykb7uFntu90fICUC30ImZNLe/+qfR6G21E="

repo=${1:?uso: bootstrap.sh <owner/repo>}
srv=$HOME/srv
pgdata=$PREFIX/var/lib/postgresql
svdir=$PREFIX/var/service
admin_dsn="postgres://postgres@/homeserver?host=$PREFIX/tmp"

echo "== Paquetes"
pkg install -y termux-services postgresql

echo "== Directorios"
mkdir -p "$srv/releases" "$srv/env" "$srv/backups" "$srv/state"
chmod 700 "$srv" "$srv/env" "$srv/backups"

echo "== PostgreSQL"
if [ ! -f "$pgdata/PG_VERSION" ]; then
	initdb -D "$pgdata" -U postgres --auth-local=trust --auth-host=scram-sha-256 -E UTF8 --locale=C
	cat >> "$pgdata/postgresql.conf" <<-EOF

	# homeserver: ajustes para ~1,4 GB de RAM libre (benchmarks del 31-10-2026)
	listen_addresses = '127.0.0.1'
	# Las apps suman 32 como mucho (platform/app), más Dossier y el updater. En una
	# instalación que ya existe lo cambia ajustar-postgres.sh.
	max_connections = 40
	shared_buffers = 32MB
	work_mem = 2MB
	maintenance_work_mem = 16MB
	effective_cache_size = 256MB
	wal_buffers = 4MB
	max_wal_size = 256MB
	EOF
	# Solo el socket local (el usuario de Termux) entra sin contraseña; por TCP,
	# cada app con su rol y contraseña.
	cat > "$pgdata/pg_hba.conf" <<-EOF
	local all postgres           trust
	host  all all 127.0.0.1/32   scram-sha-256
	EOF
fi

# Arranca runit si no está en marcha y activa PostgreSQL.
set +eu
. "$PREFIX/etc/profile.d/start-services.sh"
set -eu

# runsvdir tarda unos segundos en ver cada servicio.
enable() {
	for _ in $(seq 20); do [ -e "$svdir/$1/supervise/ok" ] && break; sleep 1; done
	sv-enable "$1"
}
enable postgres
for _ in $(seq 30); do pg_isready -q -h "$PREFIX/tmp" && break; sleep 1; done
psql -h "$PREFIX/tmp" -U postgres -tAc "SELECT 1 FROM pg_database WHERE datname = 'homeserver'" | grep -q 1 ||
	createdb -h "$PREFIX/tmp" -U postgres homeserver

echo "== Updater"
if [ ! -f "$srv/env/updater.env" ]; then
	umask 077
	cat > "$srv/env/updater.env" <<-EOF
	REPO=$repo
	ADMIN_DATABASE_URL=$admin_dsn
	EOF
	umask 022
fi

# firmada <carpeta>: su release.json lleva la firma de alguna de las claves y dice
# que el paquete es pkg.tar.gz. Lo mismo que hace el updater (platform/firma).
firmada() {
	{ printf 'homeserver-release-v1\n' && cat "$1/release.json"; } > "$1/mensaje" || return 1
	vale=
	for clave in $claves; do
		# Una clave ed25519 en PEM es este principio, siempre igual, y la clave.
		printf -- '-----BEGIN PUBLIC KEY-----\nMCowBQYDK2VwAyEA%s\n-----END PUBLIC KEY-----\n' "$clave" > "$1/clave.pem"
		if openssl pkeyutl -verify -pubin -inkey "$1/clave.pem" -rawin -in "$1/mensaje" \
			-sigfile "$1/release.json.sig" > /dev/null 2>&1; then
			vale=si
		fi
	done
	[ -n "$vale" ] || { echo "La firma de la release no es válida." >&2; return 1; }
	# Cada objeto de release.json, en una línea: el del paquete lleva su nombre y su
	# SHA-256 juntos.
	sum=$(sha256sum "$1/pkg.tar.gz" | cut -d ' ' -f 1)
	tr -d ' \n\t' < "$1/release.json" | tr '{}' '\n\n' | grep -F "\"name\":\"$paquete\"" | grep -qF "\"sha256\":\"$sum\"" ||
		{ echo "El paquete descargado no es el de la release firmada." >&2; return 1; }
}

# Primera versión: la descarga a mano; desde ahí la gestiona el updater.
if [ ! -e "$srv/current" ]; then
	paquete=homeserver_android_arm64.tar.gz
	url=https://github.com/$repo/releases/latest/download
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	curl -fsSL -o "$tmp/pkg.tar.gz" "$url/$paquete"
	if [ -n "$claves" ]; then
		pkg install -y openssl-tool
		for f in release.json release.json.sig; do
			curl -fsSL -o "$tmp/$f" "$url/$f" || { echo "La última release no está firmada (falta $f)." >&2; exit 1; }
		done
		firmada "$tmp" || exit 1
		por=firma
	else
		echo "AVISO: no se comprueba ninguna firma; solo checksums.txt"
		curl -fsSL -o "$tmp/checksums.txt" "$url/checksums.txt"
		(cd "$tmp" && grep "$paquete" checksums.txt | sed "s/$paquete/pkg.tar.gz/" | sha256sum -c -)
		por=checksums
	fi
	# Dentro, casi todo bin/ son enlaces a bin/hs, el único programa de Go: relativos, así
	# que valen también después de mover la carpeta.
	mkdir "$tmp/x" && tar -xzf "$tmp/pkg.tar.gz" -C "$tmp/x"
	tag=$(cat "$tmp/x/VERSION")
	# Lo que lee «updater volver» para decir cómo se comprobó (internal/updater/github.go).
	printf '{"por":"%s","sha256":"%s"}' "$por" "$(sha256sum "$tmp/pkg.tar.gz" | cut -d ' ' -f 1)" > "$tmp/x/verificada.json"
	rm -rf "$srv/releases/$tag"
	mv "$tmp/x" "$srv/releases/$tag"
	ln -s "releases/$tag" "$srv/current"
fi

# service <nombre> <órdenes>: crea un servicio runit con su log y lo activa.
service() {
	name=$1
	mkdir -p "$svdir/$name/log"
	printf '#!%s/bin/sh\nexec 2>&1\n%s\n' "$PREFIX" "$2" > "$svdir/$name/run"
	chmod 755 "$svdir/$name/run"
	ln -sf "$PREFIX/share/termux-services/svlogger" "$svdir/$name/log/run"
	enable "$name"
}

service homeserver-updater "set -a; . $srv/env/updater.env; set +a
exec $srv/current/bin/updater"

echo "== Vigilante de red"
# Reinicia la wifi si el móvil deja de llegar al router (ver internal/netwatch).
service netwatch "exec $srv/current/bin/netwatch"

echo "== Acceso público"
# Tailscale en modo userspace como nodo aparte («xperia-web») para Funnel, y la
# pasarela con login (internal/gateway) a la que Funnel envía el tráfico. Tras el
# primer arranque hay que autorizar el nodo, activar Funnel y fijar la
# contraseña: ver el runbook.
mkdir -p "$srv/tailscale" && chmod 700 "$srv/tailscale"
touch "$srv/env/gateway.env" && chmod 600 "$srv/env/gateway.env"
service tailscale_web "exec $srv/current/bin/tailscaled --tun=userspace-networking --statedir=$srv/tailscale --socket=$srv/tailscale/tailscaled.sock --port=0"
service gateway "set -a; . $srv/env/gateway.env; set +a
exec $srv/current/bin/gateway"

echo "== Arranque"
mkdir -p "$HOME/.termux/boot"
cat > "$HOME/.termux/boot/20-services" <<EOF
#!$PREFIX/bin/sh
# Arranca runit (PostgreSQL, updater y apps) tras el arranque del móvil.
termux-wake-lock
. $PREFIX/etc/profile.d/start-services.sh
EOF
chmod 700 "$HOME/.termux/boot/20-services"

echo "Listo. Logs en $PREFIX/var/log/sv/<servicio>/current"
