#!/usr/bin/env bash
# Compila lo que se despliega en el móvil (android/arm64; platform/netfix arregla el
# DNS allí): hs, que lleva todas las apps y los servicios, y Tailscale.
# Uso: deploy/build.sh <tag>
#        deja en dist/ homeserver_android_arm64.tar.gz y checksums.txt
#      deploy/build.sh --binarios <dir>
#        solo los binarios de ese paquete, en <dir>
#      deploy/build.sh --comprobar [os/arch...]
#        solo comprueba que compila y, para android/arm64 (lo que mira si no se dice
#        otra cosa), que el paquete sale bien y no se pasa de tamaño, sin tocar dist/
#
# Los binarios son reproducibles: con el mismo commit salen iguales, byte a byte, en
# Linux y en Windows, sea cual sea el tag (hs lo lee del fichero VERSION). Así se
# comprueba desde el PC que CI ha compilado este código y no otro. Hay que partir del
# commit tal cual está en git («git archive» o un worktree limpio).
set -euo pipefail
uso='uso: build.sh <tag> | --binarios <dir> | --comprobar [os/arch...]'
modo=paquete
case ${1:-} in
--binarios)
	modo=binarios salida=${2:?$uso}
	# Absoluta antes de cambiar de carpeta.
	mkdir -p "$salida" && salida=$(cd "$salida" && pwd)
	if [ -n "$(ls -A "$salida")" ]; then
		echo "$salida no está vacía: se mezclarían con otros binarios" >&2
		exit 1
	fi
	;;
--comprobar) modo=comprobar && shift ;;
'' | -*) echo "$uso" >&2 && exit 2 ;;
*) tag=$1 ;;
esac
cd "$(dirname "$0")/.."

# El Go exacto de go.mod (lo descarga si falta) y nada de la configuración de Go de
# esta máquina, que podría cambiar los binarios.
GOTOOLCHAIN=$(tr -d '\r' < go.mod | awk '$1 == "go" { v = "go" $2 } $1 == "toolchain" { t = $2 } END { print t ? t : v }')
export GOTOOLCHAIN GOENV=off GOWORK=off CGO_ENABLED=0
unset GOROOT GOFLAGS GOEXPERIMENT GOFIPS140 GOARM64 GOAMD64 GOOS GOARCH

# La versión de Tailscale está en tools/tailscale/go.mod. vulncheck.sh lee de aquí
# los tags.
TAILSCALE_TAGS=ts_omit_ssh,ts_omit_taildrop,ts_omit_systray

# compile_hs <os> <arch> <salida>: sin datos de git (-buildvcs), que dependen de cómo se
# haya bajado el código.
compile_hs() {
	GOOS=$1 GOARCH=$2 go build -trimpath -buildvcs=false -ldflags "-s -w" -o "$3/hs" ./cmd/hs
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

# paquete <tag> <binarios> <salida>: los binarios, los enlaces a hs de cada app y cada
# servicio (bin/gastos -> hs), apps.json, builds.json y VERSION. Falla si ocupa más de
# lo previsto. Lo hace cmd/release, que en Windows también sabe hacer enlaces.
paquete() {
	go run ./cmd/release paquete -tag "$1" -bin "$2" -dir "$3"
}

# comprobar_lf: lo que se incrusta en los binarios tiene que ser lo de git. Con
# finales de línea de Windows (un checkout anterior a .gitattributes, o un fichero
# escrito por otro programa) git no ve ningún cambio, pero el binario sale distinto.
comprobar_lf() {
	# El patrón, fuera del $(…): el bash de Git para Windows se come el \r ahí dentro.
	local malos patron=$'\r$'
	malos=$(grep -rIlU "$patron" apps cmd internal platform deploy/apps.json || true)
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
		compile_hs "${target%/*}" "${target#*/}" "$out"
		if [ "$target" = android/arm64 ]; then
			compile_tailscale "$out"
			paquete comprobar "$out" "$tmp"
		fi
		echo "compila para $target"
	done
	;;
binarios)
	comprobar_lf
	compile_hs android arm64 "$salida"
	compile_tailscale "$salida"
	;;
paquete)
	comprobar_lf
	rm -rf dist
	stage=dist/stage
	mkdir -p "$stage"
	compile_hs android arm64 "$stage"
	compile_tailscale "$PWD/$stage"
	paquete "$tag" "$stage" dist
	rm -rf "$stage"
	(cd dist && sha256sum ./*.tar.gz | sed 's|\./||' > checksums.txt)
	ls -l dist
	;;
esac
