#!/bin/sh
# Pasa la evaluación de Talia con el modelo de verdad, en el móvil (Termux) o en un Linux.
#
#   evaluar.sh <binario> <claves.env> [opciones: -tope 0.50 -categoria tiempo,hilo -solo hilo-0 -veces 3 …]
#
# claves.env lleva LLM_BASE_URL, LLM_API_KEY y LLM_MODEL (vale el del asistente). Solo lo lee
# el binario, y no lo enseña. La base de datos es otra, que se crea aquí en una carpeta
# temporal, solo por socket, y se borra al acabar: la de verdad no se toca.
set -eu
bin="$1"; claves="$2"; shift 2
case "$bin" in /*) ;; *) bin="$(pwd)/$bin" ;; esac
case "$claves" in /*) ;; *) claves="$(pwd)/$claves" ;; esac
# Corto: la ruta de un socket no pasa de unos 100 caracteres.
d="$(mktemp -d "${TMPDIR:-/tmp}/ev.XXXXXX")"
trap 'pg_ctl -D "$d/pg" -m immediate stop >/dev/null 2>&1 || true; rm -rf "$d"' EXIT
trap "exit 130" INT TERM HUP
mkdir "$d/s"
initdb -D "$d/pg" -U evaluacion -A trust -E UTF8 --locale=C --no-sync >/dev/null
pg_ctl -D "$d/pg" -w -l "$d/log" -o "-c listen_addresses= -c unix_socket_directories=$d/s -c fsync=off -c shared_buffers=16MB -c max_connections=40" start >/dev/null
createdb -h "$d/s" -U evaluacion evaluacion
cd "$d"
env -u DATABASE_URL TEST_DATABASE_URL="postgres://evaluacion@/evaluacion?host=$d/s" "$bin" -test.run '^TestEvaluacion$' -test.timeout 60m -claves "$claves" "$@"
