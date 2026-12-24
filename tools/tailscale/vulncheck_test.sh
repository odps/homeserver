#!/usr/bin/env bash
# Prueba vulncheck.sh con un govulncheck de mentira.
# Uso: bash tools/tailscale/vulncheck_test.sh
set -euo pipefail
script=$(cd "$(dirname "$0")" && pwd)/vulncheck.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

cat > "$tmp/govulncheck" <<'GV'
#!/usr/bin/env bash
# Como el de verdad: con -format json acaba bien aunque encuentre algo.
[ "$GOOS/$GOARCH" = android/arm64 ] || { echo "plataforma $GOOS/$GOARCH" >&2; exit 2; }
[[ " $* " == *" -tags ts_omit_"* ]] || { echo "sin tags" >&2; exit 2; }
cat "$SALIDA"
[ -z "${GV_FALLA:-}" ] || { echo "sin red" >&2; exit 1; }
GV
chmod +x "$tmp/govulncheck"
export GOVULNCHECK=$tmp/govulncheck SALIDA=$tmp/salida.json ADMITIDAS=$tmp/admitidas.txt
printf '# comentario con GO-2026-0009 dentro\nGO-2026-0001  motivo\n' > "$ADMITIDAS"

sbom='{"SBOM":{"modules":[{"path":"tailscale.com"}]}}'
usada() { echo '{"finding":{"osv":"'"$1"'","fixed_version":"v2","trace":[{"module":"m","version":"v1","function":"F"}]}}'; }
sin_usar() { echo '{"finding":{"osv":"'"$1"'","trace":[{"module":"m","version":"v1"}]}}'; }

fallos=0
# caso <nombre> <estado esperado> <texto esperado> <json…>
caso() {
	local nombre=$1 quiero=$2 texto=$3 estado=0
	shift 3
	printf '%s\n' "$@" > "$SALIDA"
	bash "$script" > "$tmp/log" 2>&1 || estado=$?
	if [ "$estado" = "$quiero" ] && grep -qF -- "$texto" "$tmp/log"; then
		echo "ok: $nombre"
	else
		echo "FALLA: $nombre (estado $estado)"
		cat "$tmp/log"
		fallos=$((fallos + 1))
	fi
}
caso "una admitida pasa" 0 "admitida: GO-2026-0001" "$sbom" "$(usada GO-2026-0001)"
caso "una nueva falla" 1 "VULNERABLE: GO-2026-0002" "$sbom" "$(usada GO-2026-0001)" "$(usada GO-2026-0002)"
caso "un comentario no admite nada" 1 "VULNERABLE: GO-2026-0009" "$sbom" "$(usada GO-2026-0009)"
caso "otra con el mismo principio falla" 1 "VULNERABLE: GO-2026-00011" "$sbom" "$(usada GO-2026-00011)"
caso "la que no se usa no cuenta" 0 "sin vulnerabilidades nuevas" "$sbom" "$(sin_usar GO-2026-0003)"
caso "avisa de la que sobra" 0 "GO-2026-0001 ya no afecta" "$sbom"
caso "si no analiza nada, falla" 1 "no ha analizado nada" '{"config":{}}'
GV_FALLA=1 caso "si govulncheck falla, falla" 1 "sin red" "$sbom"

[ "$fallos" = 0 ] || { echo "$fallos casos fallan"; exit 1; }
