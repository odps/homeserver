#!/usr/bin/env bash
# Pasa govulncheck al Tailscale que se compila para el móvil, con su plataforma y
# sus tags. Falla si el código llega a usar algo con una vulnerabilidad conocida que
# no esté en vulnerabilidades-admitidas.txt. Lo llama ci.yml; se prueba con
# vulncheck_test.sh.
set -euo pipefail
cd "$(dirname "$0")"
admitidas=${ADMITIDAS:-vulnerabilidades-admitidas.txt}
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

if [ -z "${GOVULNCHECK:-}" ]; then
	# Primero se compila para esta máquina: con GOOS=android, «go run» haría un
	# govulncheck que aquí no se puede ejecutar.
	(cd "$tmp" && GOBIN=$(cygpath -w "$tmp" 2>/dev/null || echo "$tmp") \
		go install golang.org/x/vuln/cmd/govulncheck@v1.9.0)
	GOVULNCHECK=$tmp/govulncheck
fi

# Los tags, los de deploy/build.sh: otros compilarían otro código.
tags=$(sed -n 's/^TAILSCALE_TAGS=//p' ../../deploy/build.sh | tr -d '\r')
[ -n "$tags" ] || { echo "no encuentro TAILSCALE_TAGS en deploy/build.sh" >&2; exit 1; }

CGO_ENABLED=0 GOOS=android GOARCH=arm64 "$GOVULNCHECK" -format json -tags "$tags" \
	tailscale.com/cmd/tailscaled tailscale.com/cmd/tailscale > "$tmp/salida.json"
# Sin la lista de módulos analizados no ha mirado nada: que no pase por bueno.
jq -se 'any(.[]; .SBOM.modules | length > 0)' "$tmp/salida.json" >/dev/null ||
	{ echo "govulncheck no ha analizado nada" >&2; exit 1; }

# Cuentan las que tienen función: el código llega a llamarla. Las demás están en
# un módulo que se descarga, pero no se usan.
jq -r 'select(.finding.trace[0].function) | .finding | "\(.osv) \(.trace[0].module) \(.trace[0].version), arreglada en \(.fixed_version // "ninguna versión")"' \
	"$tmp/salida.json" | tr -d '\r' | sort -u > "$tmp/halladas"
{ grep -oE '^GO-[0-9]+-[0-9]+' "$admitidas" || true; } | sort -u > "$tmp/admitidas"

fallo=0
while read -r id resto; do
	if grep -qxF "$id" "$tmp/admitidas"; then
		echo "admitida: $id $resto"
	else
		echo "VULNERABLE: $id $resto (https://pkg.go.dev/vuln/$id)" >&2
		fallo=1
	fi
done < "$tmp/halladas"
while read -r id; do
	if ! grep -q "^$id " "$tmp/halladas"; then
		echo "::warning::$id ya no afecta a Tailscale: se puede quitar de $(basename "$admitidas")"
	fi
done < "$tmp/admitidas"
[ "$fallo" = 0 ] && echo "Tailscale: sin vulnerabilidades nuevas"
exit "$fallo"
