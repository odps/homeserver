#!/usr/bin/env bash
# Prueba ajustar-postgres.sh con un PostgreSQL y un runit de verdad, en un
# contenedor desechable. Necesita Docker.
# Uso: bash deploy/termux/ajustar-postgres_test.sh
set -euo pipefail
cd "$(dirname "$0")"

read -r -d '' dentro <<'IN' || true
set -eu
export PREFIX=/t PATH=$PATH:/usr/lib/postgresql/18/bin
cat > /ajustar.sh
apt="apt-get -qq -o Acquire::Retries=3" # en el CI, que un corte de red no la tire
$apt update >/dev/null && $apt install -y runit >/dev/null 2>&1
conf=$PREFIX/var/lib/postgresql/postgresql.conf
sv=$PREFIX/var/service/postgres
mkdir -p $PREFIX/tmp $PREFIX/var/lib $sv
chown -R postgres $PREFIX
como() { setpriv --reuid=postgres --regid=postgres --clear-groups env HOME=/tmp "$@"; }
valor() { como psql -h $PREFIX/tmp -U postgres -tAc 'SHOW max_connections'; }
listo() { for _ in $(seq 30); do sleep 1; como pg_isready -q -h $PREFIX/tmp && return; done; echo "PostgreSQL no arranca"; exit 1; }
como initdb -D $PREFIX/var/lib/postgresql -U postgres --auth-local=trust -E UTF8 --locale=C >/dev/null 2>&1
# Como lo deja bootstrap.sh: su bloque va detrás del max_connections de initdb.
printf "\n# homeserver: ajustes\nmax_connections = 30\nunix_socket_directories = '$PREFIX/tmp'\n" >> $conf
cp -p $conf /original
printf '#!/bin/sh\nexec 2>&1\nif [ -e /no-arranca ] && grep -q "^max_connections = 40" %s; then exit 1; fi\nexec postgres -D %s\n' \
	$conf $PREFIX/var/lib/postgresql > $sv/run
chmod 755 $sv/run
como runsvdir $PREFIX/var/service >/dev/null 2>&1 &
listo

fallos=0
# caso <nombre> <estado> <texto en la salida> <valor en marcha> <líneas cambiadas en el fichero>
caso() {
	estado=0
	como env PLAZO=10 dash /ajustar.sh > /salida 2>&1 || estado=$?
	cambios=$(diff /original $conf | grep -c '^>' || true)
	if [ $estado = "$2" ] && grep -q "$3" /salida && [ "$(valor)" = "$4" ] && [ "$cambios" = "$5" ]; then
		echo "ok: $1"
	else
		echo "FALLA: $1 (estado $estado, en marcha $(valor), $cambios líneas cambiadas)"
		cat /salida
		fallos=1
	fi
}
# de_nuevo: vuelve a dejarlo con 30.
de_nuevo() { cp -p /original $conf; rm -f $conf.antes-*; como sv interrupt $sv; sleep 2; listo; }

# Una app con su conexión abierta: con TERM, PostgreSQL esperaría a que se fuera.
como psql -h $PREFIX/tmp -U postgres -c 'SELECT pg_sleep(600)' >/dev/null 2>&1 &
sleep 1
caso "lo cambia con clientes conectados" 0 'Listo: max_connections = 40' 40 1
cmp /original $conf.antes-* || { echo "FALLA: la copia no es la original"; fallos=1; }
caso "repetirlo no hace nada" 0 'Ya está' 40 1

de_nuevo
como env PGAPPNAME=pg_dump psql -h $PREFIX/tmp -U postgres -c 'SELECT pg_sleep(600)' >/dev/null 2>&1 &
sleep 1
caso "no corta una copia en curso" 1 'copia de la base en curso' 30 0

de_nuevo
echo 'max_connections = 25' >> $PREFIX/var/lib/postgresql/postgresql.auto.conf
caso "otro fichero manda: ni reinicia" 1 'leería 25 en vez de 40' 30 0
sed -i /max_connections/d $PREFIX/var/lib/postgresql/postgresql.auto.conf

touch /no-arranca
caso "si no arranca, restaura" 1 'funciona, con la configuración anterior' 30 0

sed -i 's/^# homeserver:.*/# otra cosa/' $conf
cp -p $conf /original
caso "sin la línea de bootstrap.sh no toca nada" 1 'cámbiala a mano' 30 0
exit $fallos
IN

docker run --rm -i --entrypoint bash public.ecr.aws/docker/library/postgres:18 -c "$dentro" < ajustar-postgres.sh
