#!/usr/bin/env bash
# Compila todas las apps y el updater para cada plataforma y deja en dist/ un
# homeserver_<os>_<arch>.tar.gz por plataforma más checksums.txt.
# Uso: deploy/build.sh <tag>
#      deploy/build.sh --comprobar [os/arch...]   solo comprueba que todo compila
#      (por defecto para el móvil, android/arm64), sin Tailscale ni tocar dist/
set -euo pipefail
tag=${1:?uso: build.sh <tag> | --comprobar [os/arch...]}
cd "$(dirname "$0")/.."

# android/arm64: el móvil (Termux); platform/netfix arregla el DNS allí.
# linux/*: Raspberry Pi y VPS.
targets=(android/arm64 linux/arm64 linux/amd64)
TAILSCALE_VERSION=v1.104.4

# Los servicios que el updater solo reinicia si su binario cambia
# (cmd/updater/restart.go) se compilan sin la versión ni el commit, que los
# harían distintos en cada release. Tailscale va aparte y tampoco los lleva.
sin_version=(cmd/netwatch)

# compile <os> <arch> <salida> <dir…>: deja en <salida> el binario de cada <dir>.
compile() {
	local os=$1 arch=$2 out=$3 dir flags
	shift 3
	for dir; do
		flags=(-ldflags "-s -w -X homeserver/platform/version.Version=$tag")
		if [[ " ${sin_version[*]} " == *" $dir "* ]]; then
			flags=(-buildvcs=false -ldflags "-s -w")
		fi
		CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath "${flags[@]}" \
			-o "$out/$(basename "$dir")" "./$dir"
	done
}

# comprobar_iguales <os> <arch> <dir>: los de sin_version, compilados con otro
# tag, salen idénticos a los de <dir> y no llevan el commit.
comprobar_iguales() {
	local dir name tag=otra-version
	mkdir -p "$3/otra"
	compile "$1" "$2" "$3/otra" "${sin_version[@]}"
	for dir in "${sin_version[@]}"; do
		name=$(basename "$dir")
		if ! cmp "$3/$name" "$3/otra/$name" || go version -m "$3/$name" | grep -q vcs.; then
			echo "$dir cambia en cada versión: el updater lo reiniciaría siempre" >&2
			return 1
		fi
	done
}

if [ "$tag" = --comprobar ]; then
	shift
	[ $# -gt 0 ] || set -- android/arm64
	tmp=$(mktemp -d)
	trap 'rm -rf "$tmp"' EXIT
	for target; do
		compile "${target%/*}" "${target#*/}" "$tmp" apps/* cmd/*
		comprobar_iguales "${target%/*}" "${target#*/}" "$tmp"
		echo "compila para $target"
	done
	exit
fi

rm -rf dist && mkdir -p dist

for target in "${targets[@]}"; do
	os=${target%/*} arch=${target#*/}
	stage=dist/stage/${os}_${arch}
	mkdir -p "$stage/bin"
	compile "$os" "$arch" "$stage/bin" apps/* cmd/*
	# Solo en el móvil: Tailscale en modo userspace para Funnel. El binario
	# oficial para Linux muere en Android (seccomp bloquea faccessat2) y la app
	# de Android no hace Funnel, así que se compila con GOOS=android.
	if [ "$os" = android ]; then
		for c in tailscaled tailscale; do
			CGO_ENABLED=0 GOOS=$os GOARCH=$arch GOFLAGS=-trimpath GOBIN= \
				go install -tags ts_omit_ssh,ts_omit_taildrop,ts_omit_systray -ldflags "-s -w" \
				"tailscale.com/cmd/$c@$TAILSCALE_VERSION"
			cp "$(go env GOPATH)/bin/${os}_${arch}/$c" "$stage/bin/"
		done
	fi
	cp deploy/apps.json "$stage/"
	echo "$tag" > "$stage/VERSION"
	# Permisos fijos: el updater respeta los del tar, y compilando en Windows
	# (si GitHub Actions no está disponible) los binarios no saldrían ejecutables.
	tar --mode=0755 --owner=0 --group=0 -czf "dist/homeserver_${os}_${arch}.tar.gz" -C "$stage" .
done

rm -rf dist/stage
(cd dist && sha256sum *.tar.gz > checksums.txt)
ls -l dist
