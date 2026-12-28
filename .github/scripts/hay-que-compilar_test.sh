#!/usr/bin/env bash
# Prueba hay-que-compilar.sh en un repositorio de usar y tirar, con un gh de mentira.
# Uso: bash .github/scripts/hay-que-compilar_test.sh
set -euo pipefail
script=$(cd "$(dirname "$0")" && pwd)/hay-que-compilar.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

mkdir "$tmp/bin" "$tmp/repo"
cat > "$tmp/bin/gh" <<'GH'
#!/usr/bin/env bash
# Solo contesta si se pregunta por lo que toca: los push a main que acabaron bien.
[ "$1 $2" = "run list" ] || exit 2
for o in "--workflow ci.yml" "--branch main" "--event push" "--status success"; do
	[[ "$*" == *"$o"* ]] || { echo "falta $o" >&2; exit 2; }
done
[ -z "${GH_FALLA:-}" ] || exit 1
echo "${BASE:-}"
GH
chmod +x "$tmp/bin/gh"
export PATH="$tmp/bin:$PATH" GITHUB_OUTPUT="$tmp/salida" GITHUB_EVENT_NAME=push

cd "$tmp/repo"
git init -q -b main
g() { git -c user.name=prueba -c user.email=prueba@example.invalid -c core.autocrlf=false -c commit.gpgsign=false "$@"; }
# commit <fichero…>: cambia esos ficheros en un commit y deja su SHA en $sha.
commit() {
	local f
	for f; do
		mkdir -p "$(dirname "$f")"
		echo "$RANDOM$RANDOM" >> "$f"
	done
	g add -A && g commit -qm prueba && sha=$(git rev-parse HEAD)
}

fallos=0
# caso <nombre> <true|false>: con la última ejecución buena en $BASE.
caso() {
	: > "$GITHUB_OUTPUT"
	if bash "$script" > "$tmp/log" 2>&1 && [ "$(cat "$GITHUB_OUTPUT")" = "compilar=$2" ]; then
		echo "ok: $1"
	else
		echo "FALLA: $1 ($(cat "$GITHUB_OUTPUT"))"
		cat "$tmp/log"
		fallos=$((fallos + 1))
	fi
}

commit main.go README.md docs/uso.md apps/a/web/ayuda.md
export BASE=$sha
commit README.md docs/uso.md docs/esquema.png apps/a/LEEME.md
caso "solo documentación" false
caso_doc=$sha
commit android/app/a.kt android/README.md android/web/a.md docs/uso.md
caso "la app de Android y documentación" false
commit main.go
caso "código" true
commit android/app/a.kt
caso "la app de Android detrás de un código sin borrador" true
BASE=$sha
commit android/app/a.kt main.go
caso "la app de Android y código" true
BASE=$caso_doc
commit README.md
caso "documentación detrás de un código que no llegó a tener borrador" true
BASE=$sha
commit apps/a/web/ayuda.md
caso "un .md que va dentro del binario" true
BASE=$sha
commit deploy/apps.json README.md
caso "código y documentación juntos" true
BASE=$sha caso "el mismo commit otra vez" false
GITHUB_EVENT_NAME=workflow_dispatch BASE=$sha caso "el mismo commit, pedido a mano" true
BASE="" caso "la primera ejecución" true
BASE=0123456789012345678901234567890123456789 caso "un commit que no está" true
g checkout -q -b otra "$caso_doc" && commit README.md
BASE=$(git rev-parse main) caso "la última buena no es anterior a esta" true
GH_FALLA=1 caso "GitHub no contesta" true

[ "$fallos" = 0 ] || { echo "$fallos casos fallan"; exit 1; }
