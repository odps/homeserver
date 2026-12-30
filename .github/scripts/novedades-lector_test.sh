#!/usr/bin/env bash
# Prueba novedades-lector.sh con un gh de mentira y con las versiones copiadas de verdad.
# Uso: bash .github/scripts/novedades-lector_test.sh
set -euo pipefail
script=$(cd "$(dirname "$0")" && pwd)/novedades-lector.sh
vendor=$(cd "$(dirname "$0")/../.." && pwd)/apps/libros/web/vendor/foliate
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

mkdir "$tmp/bin"
cat > "$tmp/bin/gh" <<'GH'
#!/usr/bin/env bash
case "$1 $2" in
"api repos/johnfactotum/foliate-js/commits/HEAD") echo "$FOLIATE" ;;
"api repos/johnfactotum/foliate-js/compare/"*) echo 12 ;;
"api repos/mozilla/pdf.js/releases/latest") [ -n "$PDF" ] && echo "$PDF" ;;
"issue list")
	[[ "$*" == *"--app github-actions"* ]] || exit 2
	echo "$SUYAS" ;;
"issue create"|"issue edit") echo "${*:2}" | head -1 >> "$HECHO" ;;
*) exit 2 ;;
esac
GH
chmod +x "$tmp/bin/gh"

mio=$(sed -nE 's/^commit ([0-9a-f]{40}).*/\1/p' "$vendor/VERSION.txt")
otro=abcdef0123456789abcdef0123456789abcdef01
fallos=0
# caso <nombre> <foliate> <pdf.js> <incidencias> <lo que hace con gh>
caso() {
	export FOLIATE=$2 PDF=$3 SUYAS=$4 HECHO="$tmp/hecho"
	: > "$HECHO"
	local estado=0
	PATH="$tmp/bin:$PATH" bash "$script" > "$tmp/salida" 2>&1 || estado=$?
	if [ "$estado" != "${ESTADO:-0}" ] || [ "$(cat "$HECHO")" != "$5" ]; then
		echo "FALLA: $1 (estado $estado): $(cat "$HECHO")"
		cat "$tmp/salida"
		fallos=$((fallos + 1))
	else
		echo "ok: $1"
	fi
}
los_dos='Lector de Libros: hay foliate-js abcdef0 y pdf.js 99.1.2'

caso "al día" "$mio" v1.0.0 '[]' ''
caso "los dos" "$otro" v99.1.2 '[]' "create --title $los_dos --body - **foliate-js**: 12 cambios desde el nuestro. [Qué ha cambiado](https://github.com/johnfactotum/foliate-js/compare/${mio:0:12}...${otro:0:12})"
caso "solo foliate-js" "$otro" v1.0.0 '[]' "create --title Lector de Libros: hay foliate-js abcdef0 --body - **foliate-js**: 12 cambios desde el nuestro. [Qué ha cambiado](https://github.com/johnfactotum/foliate-js/compare/${mio:0:12}...${otro:0:12})"
caso "ya avisado, y sigue abierta" "$otro" v99.1.2 "[{\"number\": 3, \"state\": \"OPEN\", \"title\": \"$los_dos\"}]" ''
caso "la cerraron sin actualizar: no insiste" "$otro" v99.1.2 "[{\"number\": 3, \"state\": \"CLOSED\", \"title\": \"$los_dos\"}]" ''
caso "algo más nuevo que la abierta: la misma, al día" "$mio" v99.1.2 \
	'[{"number": 9, "state": "OPEN", "title": "Otra cosa"}, {"number": 3, "state": "OPEN", "title": "Lector de Libros: hay pdf.js 98.0.0"}, {"number": 2, "state": "CLOSED", "title": "Lector de Libros: hay pdf.js 97.0.0"}]' \
	"edit 3 --title Lector de Libros: hay pdf.js 99.1.2 --body - **pdf.js**: la 99.1.2; tenemos la $(sed -nE 's/^ \* pdfjsVersion = ([0-9.]+)\r?$/\1/p' "$vendor/vendor/pdfjs/pdf.mjs"). [Qué ha cambiado](https://github.com/mozilla/pdf.js/releases), y [si arregla algo de seguridad](https://github.com/mozilla/pdf.js/security/advisories)"
ESTADO=1 caso "lo que no parece una versión no se escribe" "$mio" 'v99 @alguien' '[]' ''
ESTADO=1 caso "sin respuesta, falla" "$mio" '' '[]' ''

[ "$fallos" = 0 ] || { echo "$fallos casos fallan"; exit 1; }
