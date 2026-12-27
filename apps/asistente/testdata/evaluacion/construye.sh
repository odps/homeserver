#!/bin/bash
# Compila la evaluación de Talia en binarios sin dependencias, para el móvil (arm64) y para
# un PC (amd64): la de ahora y la de la versión anterior, para comparar.
#
#   apps/asistente/testdata/evaluacion/construye.sh <carpeta de salida> [versión anterior]
#
# Se hace en Docker y no toca el repositorio. No necesita ninguna clave.
set -euo pipefail
out="${1:?falta la carpeta de salida}"; antes="${2:-f4f2894}"
repo="$(cd "$(dirname "$0")/../../../.." && pwd)"
mkdir -p "$out"; out="$(cd "$out" && { pwd -W 2>/dev/null || pwd; })"

read -r -d '' dentro <<'IN' || true
set -euo pipefail
mkdir /w && cd /w && tar -xif -
a=antes/apps/asistente; n=nueva/apps/asistente
# La versión anterior, con el arnés de ahora y su adaptador. Lo único que se le cambia es de
# dónde saca la hora: tiene que ser la del escenario.
mkdir -p $a/testdata/evaluacion
cp $n/evalua_test.go $n/evalua_apps_test.go $a/
cp $n/testdata/evaluacion/*.json $a/testdata/evaluacion/
cp $n/testdata/evaluacion/antes/evalua_version_test.go.txt $a/evalua_version_test.go
[ "$(grep -c 'systemPrompt(c, time.Now())' $a/agent.go)" = 1 ] || { echo "agent.go de la anterior no es el que se esperaba"; exit 1; }
sed -i 's/systemPrompt(c, time.Now())/systemPrompt(c, evHoraDe(a))/' $a/agent.go
# Para el móvil, android como en deploy/build.sh: es lo que sabe dónde están allí los certificados.
for v in nueva antes; do for arq in arm64 amd64; do
  so=linux; [ $arq = amd64 ] || so=android
  (cd $v && CGO_ENABLED=0 GOOS=$so GOARCH=$arq go test -c -trimpath -ldflags='-s -w' -o /salida/evaluacion-$v-$arq ./apps/asistente) || touch /mal &
done; done; wait
[ ! -e /mal ]
cp $n/testdata/evaluacion/evaluar.sh /salida/
ls -l /salida
IN
{ tar -C "$repo" --exclude=.git --exclude=./dist --exclude='*.exe' --transform 's,^\.,nueva,' -cf - .
  git -C "$repo" archive --prefix=antes/ "$antes"; } |
  MSYS_NO_PATHCONV=1 docker run -i --rm -v "$out:/salida" -v hsf0-gocache:/root/.cache -v hsf0-gomod:/go/pkg/mod golang:1.27.5 bash -c "$dentro"
