#!/data/data/com.termux/files/usr/bin/sh
# Pone max_connections = 40 en un PostgreSQL que preparó bootstrap.sh con menos
# (bootstrap.sh solo escribe la configuración la primera vez). Repetirlo no hace
# nada si ya está.
#
#   sh ajustar-postgres.sh
#
# Reinicia PostgreSQL: unos segundos sin base de datos, y se corta lo que esté a
# medias. Mejor cuando nadie lo esté usando. Solo cambia la línea que añadió
# bootstrap.sh, deja antes una copia y, si PostgreSQL no vuelve, la restaura.
set -eu
nuevo=40
plazo=${PLAZO:-90} # segundos para parar y volver a arrancar
pgdata=$PREFIX/var/lib/postgresql
servicio=$PREFIX/var/service/postgres
conf=$pgdata/postgresql.conf

falla() { echo "ERROR: $*" >&2; exit 1; }
consulta() { psql -h "$PREFIX/tmp" -U postgres -d postgres -tAXc "$1"; }
proceso() { head -n 1 "$pgdata/postmaster.pid" 2>/dev/null || true; }
# lineas <fichero>: las max_connections que hay a partir de la marca de bootstrap.sh.
lineas() { sed -n '/^# homeserver:/,$ s/^max_connections *= *\([0-9][0-9]*\).*$/\1/p' "$1"; }

# reinicia: lo para con INT, el cierre rápido, que corta las conexiones. No vale
# «sv restart»: manda TERM, y PostgreSQL esperaría a que todas las apps se
# desconecten. Lo vuelve a arrancar runit, y se espera a que acepte conexiones.
reinicia() {
	antes=$(proceso)
	if [ -n "$antes" ]; then sv interrupt "$servicio" || return 1; fi
	espera "$antes"
}
# espera <proceso anterior>: hasta que responda uno distinto.
espera() {
	i=0
	while [ "$i" -lt "$plazo" ]; do
		ahora=$(proceso)
		if [ -n "$ahora" ] && [ "$ahora" != "$1" ] && pg_isready -q -h "$PREFIX/tmp"; then return 0; fi
		sleep 1
		i=$((i + 1))
	done
	return 1
}

# Todo lo que puede ir mal sin haber tocado nada, primero.
[ -f "$conf" ] || falla "no encuentro $conf"
pg_isready -q -h "$PREFIX/tmp" || falla "PostgreSQL no responde: no toco nada"
actual=$(consulta 'SHOW max_connections')
en_fichero=$(lineas "$conf")
case $en_fichero in
'' | *[!0-9]*) falla "no encuentro en $conf la línea max_connections de bootstrap.sh (o hay varias): cámbiala a mano" ;;
esac
if [ "$actual" -ge "$nuevo" ]; then
	echo "Ya está: max_connections = $actual"
	exit 0
fi
# La señal va al proceso del servicio: tiene que ser el propio PostgreSQL.
sv status "$servicio" | grep -q "(pid $(proceso))" || falla "el servicio postgres de runit no es el PostgreSQL en marcha"
[ "$(consulta "SELECT count(*) FROM pg_stat_activity WHERE application_name = 'pg_dump'")" = 0 ] ||
	falla "hay una copia de la base en curso (¿un despliegue?): espera a que acabe"

copia=$conf.antes-$(date +%Y%m%d-%H%M%S)
cp -p "$conf" "$copia"
echo "Copia de la configuración: $copia"
restaura() { cp -p "$copia" "$conf.tmp" && mv "$conf.tmp" "$conf"; }

# A un fichero aparte y de una vez, para no dejarlo nunca a medias.
cp -p "$conf" "$conf.tmp"
sed '/^# homeserver:/,$ s/^\(max_connections *= *\)[0-9][0-9]*/\1'"$nuevo"'/' "$conf" > "$conf.tmp"
mv "$conf.tmp" "$conf"

# Lo que PostgreSQL entendería al arrancar, con todo el fichero (y con
# postgresql.auto.conf, que manda sobre él).
leido=$(postgres -D "$pgdata" -C max_connections) || leido="un error"
if [ "$leido" != "$nuevo" ]; then
	restaura
	falla "con el cambio, PostgreSQL leería $leido en vez de $nuevo: no lo reinicio y dejo la configuración como estaba"
fi

echo "Reinicio PostgreSQL (max_connections $actual -> $nuevo)"
# Aunque se cierre la terminal, se llega hasta el final.
trap '' HUP INT TERM
if reinicia && [ "$(consulta 'SHOW max_connections')" = "$nuevo" ]; then
	echo "Listo: max_connections = $nuevo"
	exit 0
fi

echo "No ha vuelto bien: restauro la configuración anterior" >&2
restaura
# Si está arrancando y muriendo, el siguiente intento de runit ya usa la
# anterior; si está en marcha pero con otro valor, hay que reiniciarlo.
if pg_isready -q -h "$PREFIX/tmp"; then reinicia || true; else espera "" || true; fi
if pg_isready -q -h "$PREFIX/tmp"; then
	falla "PostgreSQL funciona, con la configuración anterior. El motivo estará en $PREFIX/var/log/sv/postgres/current"
fi
falla "ATENCIÓN: PostgreSQL no responde ni con la configuración anterior. Mira $PREFIX/var/log/sv/postgres/current"
