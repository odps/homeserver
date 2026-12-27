#!/usr/bin/env bash
# Falla si, desde la última versión publicada, api/openapi ha perdido algo que alguien ya
# puede estar usando (cmd/hs/openapi.go dice qué). Lo llama ci.yml; se prueba con
# api-compatible_test.sh.
#
# Uso: bash .github/scripts/api-compatible.sh [commit]
#
# Con la publicada y no con el push de antes: lo que está en el móvil es ella, y así un
# push que rompe la API no deja de fallar porque el siguiente ya no la cambie.
#
# Sin ninguna publicada, o sin api/openapi en ella (la primera vez), no hay con qué
# comparar: lo dice y pasa. Si no se puede saber o traer, falla: si no, el día que GitHub
# no lo dé dejaría de mirarse sin que nadie lo note.
set -euo pipefail

if [ $# -gt 0 ]; then
	base=$1
else
	# El tag se crea al publicar y empieza por la fecha: el último en orden es el de ahora.
	base=$(git ls-remote --tags --refs origin 'v*' |
		sed -nE 's#^([0-9a-f]{40,64})\trefs/tags/(v[0-9]{8}\.[0-9]{6}-[0-9a-f]{7,})$#\2 \1#p' | sort | tail -n 1 | cut -d' ' -f2)
	if [ -z "$base" ]; then
		echo "Aún no hay ninguna versión publicada: no se compara la API"
		exit 0
	fi
fi
[[ "$base" =~ ^[0-9a-f]{40,64}$ ]] || { echo "«$base» no es un commit" >&2; exit 2; }
if ! git cat-file -e "$base^{commit}" 2>/dev/null; then
	git fetch --quiet --no-tags --depth=1 origin "$base"
fi
if [ -z "$(git ls-tree "$base" api/openapi/)" ]; then
	echo "En $base aún no había api/openapi: no hay nada que comparar"
	exit 0
fi
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
git archive "$base" api/openapi | tar -x -C "$tmp"
go run ./cmd/hs openapi -contra "$tmp/api/openapi"
echo "La API sigue valiendo para quien la usaba en $base"
