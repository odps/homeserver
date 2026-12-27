#!/usr/bin/env bash
# Prueba api-compatible.sh en repositorios de usar y tirar, con un go de mentira que
# compara dos ficheros. Qué es compatible lo prueba cmd/hs.
# Uso: bash .github/scripts/api-compatible_test.sh
set -euo pipefail
script=$(cd "$(dirname "$0")" && pwd)/api-compatible.sh
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

mkdir "$tmp/bin"
cat > "$tmp/bin/go" <<'GO'
#!/usr/bin/env bash
[ "$1 $2 $3 $4" = "run ./cmd/hs openapi -contra" ] || exit 2
echo "se compara"
cmp "$5/gastos.json" api/openapi/gastos.json
GO
chmod +x "$tmp/bin/go"
export PATH="$tmp/bin:$PATH"

git init -q -b main "$tmp/origen"
cd "$tmp/origen"
git config uploadpack.allowAnySHA1InWant true # como GitHub
g() { git -c user.name=prueba -c user.email=prueba@example.invalid -c core.autocrlf=false -c commit.gpgsign=false "$@"; }
commit() { g add -A && g commit -qm prueba && sha=$(git rev-parse HEAD); }
echo a > main.go && commit && sin=$sha
mkdir -p api/openapi && echo 1 > api/openapi/gastos.json && commit && con=$sha
echo b > main.go && commit
# Como lo deja actions/checkout: solo el último commit.
git clone -q --depth=1 "file://$tmp/origen" "$tmp/repo"
cd "$tmp/repo"

fallos=0
# caso <nombre> <0|1> <texto que sale> <argumentos…>
caso() {
	local nombre=$1 quiero=$2 texto=$3 da=0
	shift 3
	bash "$script" "$@" > "$tmp/log" 2>&1 || da=1
	if [ "$da" = "$quiero" ] && grep -q -- "$texto" "$tmp/log"; then
		echo "ok: $nombre"
	else
		echo "FALLA: $nombre ($da)"
		cat "$tmp/log"
		fallos=$((fallos + 1))
	fi
}

publica() { git -C "$tmp/origen" tag "$1" "$2"; }
caso "sin ninguna publicada" 0 "Aún no hay ninguna"
publica v20260101.000000-aaaaaaa "$sin"
caso "la publicada aún no tenía API" 0 "aún no había"
publica v20260102.000000-bbbbbbb "$con"
git -C "$tmp/origen" tag v9-a-mano "$sin" # no es de CI
caso "vacío no es la publicada" 1 "no es un commit" ""
caso "algo que no es un commit" 1 "no es un commit" --upload-pack=x
caso "un commit que no se puede traer" 1 "" 0123456789012345678901234567890123456789
caso "cuando aún no había API" 0 "aún no había" "$sin"
caso "la misma" 0 "se compara" "$con"
caso "la misma que la publicada" 0 "se compara"
echo 2 > api/openapi/gastos.json
caso "otra" 1 "se compara" "$con"
caso "otra que la publicada, también en el push siguiente" 1 "se compara"
git remote set-url origin "file://$tmp/no-existe"
caso "no se sabe cuál es la publicada" 1 ""

[ "$fallos" = 0 ] || { echo "$fallos casos fallan"; exit 1; }
