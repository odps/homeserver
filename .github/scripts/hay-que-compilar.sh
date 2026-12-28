#!/usr/bin/env bash
# Dice si este push cambia algo que vaya en la release, y no solo documentación:
# escribe «compilar=true» o «compilar=false» en $GITHUB_OUTPUT. Lo llama ci.yml; se
# prueba con hay-que-compilar_test.sh.
#
# Compara con el último push a main que CI terminó bien, no con el anterior: si en
# ese falló CI, o GitHub lo canceló porque llegó otro, sus cambios siguen sin
# borrador aunque este solo toque el README. Ante la duda, se compila.
#
# Si lo ha lanzado una persona a mano (gh workflow run ci.yml), quiere un borrador: se
# compila siempre.
#
# Es documentación docs/ y cualquier .md, menos los de una carpeta web/, que se
# incrusta entera en su binario. Y android/ no va en la release: la app se publica aparte
# (docs/despliegue.md).
set -euo pipefail

compilar=true
if [ "${GITHUB_EVENT_NAME:-}" = workflow_dispatch ]; then
	echo "Pedido a mano: se compila"
elif ! base=$(gh run list --workflow ci.yml --branch main --event push --status success \
	--limit 1 --json headSha --jq '.[0].headSha // empty' | tr -d '\r'); then
	echo "::warning::GitHub no dice cuál fue la última ejecución buena: se compila"
elif [ -z "$base" ] || ! git merge-base --is-ancestor "$base" HEAD 2>/dev/null; then
	echo "No hay una ejecución buena anterior a este commit: se compila"
elif git diff --quiet "$base" HEAD -- . ':(exclude)docs' ':(exclude)*.md' ':(exclude)android' &&
	git diff --quiet "$base" HEAD -- ':(glob)**/web/**/*.md' ':(exclude)android'; then
	echo "Desde $base solo han cambiado la documentación o la app de Android: no se crea borrador"
	compilar=false
else
	echo "Hay cambios de código desde $base: se compila"
fi
echo "compilar=$compilar" >> "$GITHUB_OUTPUT"
