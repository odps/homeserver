#!/usr/bin/env bash
# Compila lo que se despliega en el móvil (android/arm64; platform/netfix arregla el
# DNS allí): las apps, los servicios y Tailscale.
# Uso: deploy/build.sh <tag>
#        deja en dist/ homeserver_android_arm64.tar.gz y checksums.txt
#      deploy/build.sh --binarios <tag> <dir>
#        solo los binarios de ese paquete, en <dir>
#      deploy/build.sh --comprobar [os/arch...]
#        solo comprueba que todo compila (por defecto android/arm64), sin tocar dist/
#
# Los binarios son reproducibles: con el mismo commit y el mismo tag salen iguales,
# byte a byte, en Linux y en Windows. Así se comprueba desde el PC que CI ha
# compilado este código y no otro. Hay que partir del commit tal cual está en git
# («git archive» o un worktree limpio).
set -euo pipefail
uso='uso: build.sh <tag> | --binarios <tag> <dir> | --comprobar [os/arch...]'
modo=paquete
case ${1:-} in
--binarios)
	modo=binarios tag=${2:?$uso} salida=${3:?$uso}
	# Absoluta antes de cambiar de carpeta.
	mkdir -p "$salida" && salida=$(cd "$salida" && pwd)
	if [ -n "$(ls -A "$salida")" ]; then
		echo "$salida no está vacía: se mezclarían con otros binarios" >&2
		exit 1
	fi
	;;
--comprobar) modo=comprobar tag=comprobar && shift ;;
'' | -*) echo "$uso" >&2 && exit 2 ;;
*) tag=$1 ;;
esac
cd "$(dirname "$0")/.."

# El Go exacto de go.mod (lo descarga si falta) y nada de la configuración de Go de
# esta máquina, que podría cambiar los binarios.
GOTOOLCHAIN=$(tr -d '\r' < go.mod | awk '$1 == "go" { v = "go" $2 } $1 == "toolchain" { t = $2 } END { print t ? t : v }')
export GOTOOLCHAIN GOENV=off GOWORK=off CGO_ENABLED=0
unset GOROOT GOFLAGS GOEXPERIMENT GOFIPS140 GOARM64 GOAMD64

# La versión de Tailscale está en tools/tailscale/go.mod. vulncheck.sh lee de aquí
# los tags.
TAILSCALE_TAGS=ts_omit_ssh,ts_omit_taildrop,ts_omit_systray

# Las apps que ya son un paquete importable (tienen app.go en vez de main.go) van dentro
# de cmd/hs, y en el paquete del móvil, bin/<app> es un enlace a hs.
en_hs=()
# Las herramientas del PC no van al móvil.
binarios=()
for dir in apps/* cmd/*; do
	if [ -f "$dir/app.go" ]; then
		en_hs+=("$(basename "$dir")")
		continue
	fi
	[ "$dir" = cmd/release ] || binarios+=("$dir")
done

# Los servicios que el updater solo reinicia si su binario cambia
# (cmd/updater/restart.go) se compilan sin la versión, que los haría distintos en
# cada release. Tailscale va aparte y tampoco la lleva.
sin_version=(cmd/netwatch cmd/hs)

# compile <os> <arch> <salida> <dir…>: deja en <salida> el binario de cada <dir>.
# Sin datos de git (-buildvcs): dependen de cómo se haya bajado el código, y el
# commit ya va en el tag.
compile() {
	local os=$1 arch=$2 out=$3 dir ldflags
	shift 3
	for dir; do
		ldflags="-s -w -X homeserver/platform/version.Version=$tag"
		if [[ " ${sin_version[*]} " == *" $dir "* ]]; then ldflags="-s -w"; fi
		GOOS=$os GOARCH=$arch go build -trimpath -buildvcs=false -ldflags "$ldflags" \
			-o "$out/$(basename "$dir")" "./$dir"
	done
}

# compile_tailscale <salida>: Tailscale en modo userspace para Funnel, solo para el
# móvil. El binario oficial para Linux muere en Android (seccomp bloquea
# faccessat2) y la app de Android no hace Funnel: se compila con GOOS=android.
compile_tailscale() {
	local c
	for c in tailscaled tailscale; do
		GOOS=android GOARCH=arm64 go -C tools/tailscale build -trimpath -buildvcs=false \
			-tags "$TAILSCALE_TAGS" -ldflags "-s -w" -o "$1/$c" "tailscale.com/cmd/$c"
	done
}

# comprobar_iguales <os> <arch> <dir>: los de sin_version, compilados con otro
# tag, salen idénticos a los de <dir>.
comprobar_iguales() {
	local dir name tag=otra-version
	mkdir -p "$3/otra"
	compile "$1" "$2" "$3/otra" "${sin_version[@]}"
	for dir in "${sin_version[@]}"; do
		name=$(basename "$dir")
		if ! cmp "$3/$name" "$3/otra/$name"; then
			echo "$dir cambia en cada versión: el updater lo reiniciaría siempre" >&2
			return 1
		fi
	done
}

# comprobar_lf: lo que se incrusta en los binarios tiene que ser lo de git. Con
# finales de línea de Windows (un checkout anterior a .gitattributes, o un fichero
# escrito por otro programa) git no ve ningún cambio, pero el binario sale distinto.
comprobar_lf() {
	# El patrón, fuera del $(…): el bash de Git para Windows se come el \r ahí dentro.
	local malos patron=$'\r$'
	malos=$(grep -rIlU "$patron" apps cmd platform deploy/apps.json || true)
	if [ -n "$malos" ]; then
		echo "Con finales de línea de Windows (hay que borrarlos y recuperarlos con git checkout):" >&2
		head -n 10 <<<"$malos" >&2
		echo "$(wc -l <<<"$malos") en total" >&2
		return 1
	fi
}

case $modo in
comprobar)
	[ $# -gt 0 ] || set -- android/arm64
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	for target; do
		out=$tmp/${target//\//_}
		mkdir "$out"
		compile "${target%/*}" "${target#*/}" "$out" "${binarios[@]}"
		comprobar_iguales "${target%/*}" "${target#*/}" "$out"
		if [ "$target" = android/arm64 ]; then compile_tailscale "$out"; fi
		echo "compila para $target"
	done
	;;
binarios)
	comprobar_lf
	compile android arm64 "$salida" "${binarios[@]}"
	compile_tailscale "$salida"
	;;
paquete)
	comprobar_lf
	rm -rf dist
	stage=dist/stage
	mkdir -p "$stage/bin"
	compile android arm64 "$stage/bin" "${binarios[@]}"
	compile_tailscale "$PWD/$stage/bin"
	for app in "${en_hs[@]}"; do ln -s hs "$stage/bin/$app"; done
	cp deploy/apps.json "$stage/"
	echo "$tag" > "$stage/VERSION"
	# Permisos fijos: el updater respeta los del tar, y compilando en Windows
	# (si GitHub Actions no está disponible) los binarios no saldrían ejecutables.
	tar --mode=0755 --owner=0 --group=0 -czf dist/homeserver_android_arm64.tar.gz -C "$stage" .
	rm -rf "$stage"
	(cd dist && sha256sum ./*.tar.gz | sed 's|\./||' > checksums.txt)
	ls -l dist
	;;
esac
