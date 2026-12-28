#!/usr/bin/env bash
# Prueba podar-releases.sh con un gh de mentira: devuelve la lista del caso y
# apunta los borrados. Uso: bash .github/scripts/podar-releases_test.sh
set -euo pipefail
script=$(cd "$(dirname "$0")" && pwd)/podar-releases.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

mkdir "$tmp/bin"
cat > "$tmp/bin/gh" <<'GH'
#!/usr/bin/env bash
case "$1 $2" in
"release list")
	[ -z "${GH_FALLA_LISTA:-}" ] || exit 1
	# Como el de verdad: respeta --limit y ordena de más nueva a más vieja.
	[ "$3" = --limit ] || exit 2
	jq --argjson n "$4" 'sort_by(.tagName) | reverse | .[:$n]' "$CASO/lista.json" ;;
"release delete")
	echo "${*:3}" >> "$CASO/borrados"
	[ "$3" != "${GH_FALLA_BORRAR:-}" ] ;;
*) exit 2 ;;
esac
GH
chmod +x "$tmp/bin/gh"

# Funciones para describir los casos. El número da la fecha del tag; las
# publicadas salen al día siguiente, salvo que se diga otra cosa.
defs='
	def dos: tostring | if length < 2 then "0" + . else . end;
	def tag($n): "v202601\($n / 24 | floor + 1 | dos).\($n % 24 | dos)0000-abcdef0";
	def rel($n): {tagName: tag($n), isDraft: false, isLatest: false, isPrerelease: false,
		publishedAt: "2026-02-\($n / 24 | floor + 1 | dos)T\($n % 24 | dos):00:00Z"};
	def bor($n): rel($n) + {isDraft: true, publishedAt: null};
	def latest: .isLatest = true;
'

fallos=0
# caso <nombre> <lista en jq> <borrados esperados en jq, en orden>
caso() {
	export CASO="$tmp/caso"
	rm -rf "$CASO" && mkdir "$CASO" && : > "$CASO/borrados"
	jq -n "$defs $2" > "$CASO/lista.json"
	jq -rn "$defs $3" | tr -d '\r' | sort > "$CASO/esperado"
	local estado=0
	PATH="$tmp/bin:$PATH" bash "$script" > "$CASO/salida" 2>&1 || estado=$?
	sort -o "$CASO/borrados" "$CASO/borrados"
	if [ "$estado" != "${ESTADO:-0}" ] || ! diff "$CASO/esperado" "$CASO/borrados"; then
		echo "FALLA: $1 (estado $estado)"
		cat "$CASO/salida"
		fallos=$((fallos + 1))
	else
		echo "ok: $1"
	fi
}
pub='" --yes --cleanup-tag"'
borr='" --yes"'

caso "sin releases" '[]' 'empty'
caso "pocas: no borra nada" '[range(5) | rel(.)] | .[4] |= latest' 'empty'
caso "publicadas: quedan las 10 últimas" \
	'[range(13) | rel(.)] | .[12] |= latest' "range(3) | tag(.) + $pub"
caso "los borradores no empujan fuera a las publicadas" \
	'[(range(5) | rel(.)), (range(5; 45) | bor(.))] | .[4] |= latest' "range(5; 35) | tag(.) + $borr"
caso "más de cien borradores tampoco esconden la latest" \
	'[(range(12) | rel(.)), (range(12; 162) | bor(.))] | .[11] |= latest' \
	"(range(2) | tag(.) + $pub), (range(12; 152) | tag(.) + $borr)"
caso "vuelta atrás: quedan una latest antigua y las 3 anteriores" \
	'[range(20) | rel(.)] | .[6] |= latest' "(0, 1, 2, 7, 8, 9) | tag(.) + $pub"
caso "un borrador antiguo publicado hoy cuenta como reciente" \
	'[range(12) | rel(.)] | .[0].publishedAt = "2026-03-01T00:00:00Z" | .[0] |= latest' "(1, 2) | tag(.) + $pub"
caso "sin latest no se borra ninguna publicada" \
	'[(range(15) | rel(.)), (range(15; 26) | bor(.))]' "tag(15) + $borr"
caso "no toca prereleases ni tags hechos a mano" \
	'[(range(3) | rel(.)), (range(3; 14) | rel(.)), bor(20)] | .[13] |= latest
		| .[0].tagName = "v1.0" | .[1].isPrerelease = true | .[14].tagName = "v0-prueba"' \
	"(2, 3) | tag(.) + $pub"
caso "la release de la app de Android no se toca, ni mal marcada" \
	'[(range(13) | rel(.)), (rel(0) | .tagName = "app" | .isPrerelease = true), (rel(0) | .tagName = "app"), (bor(0) | .tagName = "app")] | .[12] |= latest' \
	"range(3) | tag(.) + $pub"
caso "un borrador con el tag de una publicada no se toca" \
	'[rel(0), bor(0), (range(1; 11) | bor(.))] | .[0] |= latest' 'empty'
ESTADO=1 GH_FALLA_LISTA=1 caso "si falla la lista, no borra nada" '[range(13) | rel(.)] | .[12] |= latest' 'empty'
export GH_FALLA_BORRAR=v20260101.000000-abcdef0
ESTADO=1 caso "si falla un borrado, sigue con los demás y avisa" \
	'[range(13) | rel(.)] | .[12] |= latest' "range(3) | tag(.) + $pub"

[ "$fallos" = 0 ] || { echo "$fallos casos fallan"; exit 1; }
