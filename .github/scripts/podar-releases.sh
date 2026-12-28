#!/usr/bin/env bash
# Borra las releases viejas que creó CI. Lo llama el job de release de ci.yml;
# se prueba en local, sin tocar GitHub, con podar-releases_test.sh.
#
# Conserva:
#   - publicadas: las 10 más recientes y, aunque queden fuera de esas 10, la
#     «latest» (la que instala el móvil) y las 3 publicadas antes que ella, que
#     son las versiones a las que se puede volver;
#   - borradores: los 10 más recientes. Se cuentan aparte: por muchos que se
#     acumulen, no empujan fuera a ninguna publicada.
# No toca prereleases ni tags que no tengan el formato de CI: las hizo alguien a
# mano, o es «app», la de la app de Android. Si GitHub no dice cuál es la «latest», no borra ninguna publicada.
set -euo pipefail

seleccion='
	def de_ci: test("^v[0-9]{8}\\.[0-9]{6}-[0-9a-f]{7}$");
	# En el orden en que se publicaron, que es en el que las instaló el móvil:
	# un borrador antiguo puede publicarse después que otro más nuevo.
	(map(select((.isDraft or .isPrerelease) | not)) | sort_by(.publishedAt) | reverse) as $pub
	# Los borradores no tienen fecha de publicación; su tag empieza por la fecha.
	| (map(select(.isDraft) | .tagName | select(de_ci)) | sort | reverse) as $borradores
	| ($pub | map(.isLatest) | index(true)) as $latest
	| (if $latest == null then empty else
		$pub | to_entries[]
		| select(.key >= 10 and (.key < $latest or .key > $latest + 3))
		| .value.tagName | select(de_ci) | "publicada \(.)"
	  end),
	  # gh borra por tag: si una publicada lo comparte, mejor no tocarlo.
	  (($borradores[10:] - ($pub | map(.tagName)))[] | "borrador \(.)")
'

# El límite es alto a propósito: la lista mezcla borradores y publicadas, y con
# uno corto los borradores podrían esconder la «latest».
lista=$(gh release list --limit 1000 --json tagName,isDraft,isLatest,isPrerelease,publishedAt)
borrar=$(jq -r "$seleccion" <<<"$lista" | tr -d '\r')

fallo=0
while read -r tipo tag; do
	[ -n "$tag" ] || continue
	echo "Borro $tipo $tag"
	# El tag de git no existe hasta que se publica: con --cleanup-tag, borrar un
	# borrador acabaría en error.
	opciones=(--yes)
	if [ "$tipo" = publicada ]; then opciones+=(--cleanup-tag); fi
	gh release delete "$tag" "${opciones[@]}" </dev/null || fallo=1
done <<<"$borrar"
exit "$fallo"
