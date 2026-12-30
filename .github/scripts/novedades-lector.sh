#!/usr/bin/env bash
# Abre una incidencia si el lector de Libros (foliate-js) o el pdf.js que lleva dentro tienen
# algo más nuevo que lo copiado en apps/libros/web/vendor/foliate. Nadie más lo diría: no son
# dependencias de Go ni de Gradle, y pdf.js abre ficheros que vienen de fuera.
#
# Lo llama cada mes novedades-lector.yml; se prueba, sin tocar GitHub, con
# novedades-lector_test.sh. No repite: por cada novedad, una incidencia; si se cierra sin
# actualizar, no vuelve a salir hasta que haya otra más nueva.
set -euo pipefail
cd "$(dirname "$0")/../.."
vendor=${VENDOR:-apps/libros/web/vendor/foliate}

falla() { echo "novedades-lector: $*" >&2; exit 1; }
# pide saca un dato de la API y comprueba su forma: viene de repositorios ajenos y acaba en un texto.
pide() {
	local v
	v=$(gh api "$1" --jq "$2" | tr -d '\r') || falla "no responde $1"
	[[ $v =~ ^$3$ ]] || falla "no entiendo lo que dice $1"
	echo "$v"
}

commit=$(sed -nE 's/^commit ([0-9a-f]{40}).*/\1/p' "$vendor/VERSION.txt")
pdf=$(sed -nE 's/^ \* pdfjsVersion = ([0-9.]+)\r?$/\1/p' "$vendor/vendor/pdfjs/pdf.mjs")
[ -n "$commit" ] && [ -n "$pdf" ] || falla "no encuentro las versiones copiadas en $vendor"

# foliate-js no publica versiones: se usa lo último de su rama principal.
foliate_nuevo=$(pide repos/johnfactotum/foliate-js/commits/HEAD .sha '[0-9a-f]{40}')
pdf_nuevo=$(pide repos/mozilla/pdf.js/releases/latest .tag_name 'v?[0-9]+(\.[0-9]+)+')
pdf_nuevo=${pdf_nuevo#v}

hay=() texto=()
if [ "$foliate_nuevo" != "$commit" ]; then
	cuantos=$(pide "repos/johnfactotum/foliate-js/compare/$commit...$foliate_nuevo" .ahead_by '[0-9]+')
	hay+=("foliate-js ${foliate_nuevo:0:7}")
	texto+=("- **foliate-js**: $cuantos cambios desde el nuestro. [Qué ha cambiado](https://github.com/johnfactotum/foliate-js/compare/${commit:0:12}...${foliate_nuevo:0:12})")
fi
if [ "$pdf_nuevo" != "$pdf" ] && [ "$(printf '%s\n' "$pdf" "$pdf_nuevo" | sort -V | tail -1)" = "$pdf_nuevo" ]; then
	hay+=("pdf.js $pdf_nuevo")
	texto+=("- **pdf.js**: la $pdf_nuevo; tenemos la $pdf. [Qué ha cambiado](https://github.com/mozilla/pdf.js/releases), y [si arregla algo de seguridad](https://github.com/mozilla/pdf.js/security/advisories)")
fi
if [ ${#hay[@]} = 0 ]; then
	echo "Al día: foliate-js ${commit:0:7} y pdf.js $pdf"
	exit 0
fi

prefijo='Lector de Libros: hay '
titulo="$prefijo${hay[0]}${hay[1]:+ y ${hay[1]}}"
cuerpo="$(printf '%s\n' "${texto[@]}")

Se copian a mano en \`$vendor\`. \`VERSION.txt\` dice qué se quitó y qué está cambiado aquí. Si no hace falta, cierra esto: no vuelve a salir hasta que haya algo más nuevo."

# Solo las de este aviso: el repositorio es público y cualquiera puede abrir una que se llame igual.
suyas=$(gh issue list --state all --app github-actions --limit 200 --json number,title,state)
mira() { jq -r --arg t "$titulo" --arg p "$prefijo" "$1" <<<"$suyas" | tr -d '\r'; }
if [ "$(mira 'any(.[]; .title == $t)')" = true ]; then
	echo "Ya está avisado: $titulo"
	exit 0
fi
abierta=$(mira 'first(.[] | select(.state == "OPEN" and (.title | startswith($p))) | .number) // empty')
if [ -n "$abierta" ]; then
	gh issue edit "$abierta" --title "$titulo" --body "$cuerpo"
else
	gh issue create --title "$titulo" --body "$cuerpo"
fi
