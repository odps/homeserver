# Desplegar

Subir código a `main` no cambia nada en el móvil. CI deja una versión en **borrador** y espera a que tú la apruebes en tu PC. Aprobar es firmar: el móvil no instala nada que no lleve tu firma, aunque alguien entre en GitHub.

Todas las órdenes se escriben en PowerShell o Terminal de Windows, dentro de la carpeta del repositorio. Hacen falta Go, git y `gh` con la sesión iniciada (`gh auth status`).

**Cuando ya tengas claves**, donde aquí pone `go run ./cmd/release` escribe `& "$HOME\.homeserver\release.exe"`. Es una copia de la herramienta que se guarda con las claves ([La copia de la herramienta](#la-copia-de-la-herramienta)). La herramienta te lo recuerda si se te olvida.

## Desplegar una versión

```
go run ./cmd/release aprobar
```

Coge el último borrador y:

1. lo descarga y mira que los ficheros sean los que dice `release.json`;
2. comprueba que el commit está en `main` y que el paquete lleva justo lo que tiene que llevar;
3. vuelve a compilar los programas en tu PC y a calcular qué código lleva cada uno (`builds.json`), y compara: tienen que salir idénticos;
4. te enseña qué cambia: commits, base de datos, qué se reinicia;
5. te pide la frase de paso y un «sí», y publica.

El móvil la instala en unos minutos y, si algo no responde, vuelve solo a la anterior. El resultado sale en el panel, en Despliegues. Solo se corta lo que cambia ([Qué se reinicia en el móvil](#qué-se-reinicia-en-el-móvil)).

Para mirar sin publicar: `go run ./cmd/release aprobar -solo-comprobar`. Para un borrador concreto, añade su nombre: `aprobar v20260102.030405-abcdef0`.

### Qué mirar antes de decir «sí»

- **Los commits.** ¿Los reconoces todos? Es lo único que la herramienta no puede saber por ti.
- **Base de datos.**
  - «añade»: se puede volver atrás sin problema.
  - «REESCRIBE DATOS», «BORRA O RESTRINGE» o «sin clase»: volver a la versión anterior no lo deshace. Comprueba antes que hay una copia de seguridad de hoy (Administración, Copias).
- **«Ese commit no está en ninguna rama de este PC».** Alguien lo ha subido desde otro sitio. Si no has sido tú, no sigas.
- **«Cambia quién puede aprobar despliegues».** Solo tiene que salir cuando cambias tú las claves.

### Si no cuadra

- **«El paquete del móvil lleva algo que no debería: ./builds.json».** Tu copia guardada de la herramienta es de antes de que todo fuera en un solo programa y no entiende el paquete nuevo. No pasa nada y no ha publicado nada: ponla al día con los pasos de [La copia de la herramienta](#la-copia-de-la-herramienta) y repite. Si después de eso dice que el paquete lleva **otra cosa** que no debería, o que falta o sobra algo, no lo publiques.
- **«El borrador no sale de este código».** CI ha compilado otra cosa. Si lo único que no cuadra es `builds.json` y esa versión cambia `cmd/release`, puede ser que tu copia de la herramienta sea más antigua: ponla al día y repite. Si no, no lo publiques: pide otro borrador con `gh workflow run ci.yml` y, si vuelve a pasar, hay que averiguar por qué. La opción `-aunque-no-cuadre "el motivo"` existe para cuando ya se sabe la causa y es inofensiva; el motivo queda apuntado en `%USERPROFILE%\.homeserver\aprobaciones.log`.
- **«No se ha podido compilar aquí».** Suele ser que no hay conexión para bajar Go o una dependencia. Repite la orden.
- **«El borrador no tiene release.json».** Es de antes de que hubiera firmas, o CI no terminó. Pide otro con `gh workflow run ci.yml`. (Un commit que solo cambie documentación o la app de Android, o vacío, no crea borrador.)
- **«Lleva el campo … que la versión que hay en el móvil no conoce».** Si se publicara, el móvil rechazaría esa versión y todas las siguientes. Primero hay que desplegar un updater que entienda ese campo, y después lo que lo usa.
- **«No puedo comprobar que la publicada la aprobaras tú».** Lo que cambia se cuenta desde la publicada, así que tiene que llevar tu firma.
  - Si es un fallo de conexión, repite la orden.
  - Si la publicaste tú a mano, mira el punto siguiente.
  - Si no la has publicado tú, **alguien ha entrado en tu GitHub**: no apruebes nada, cambia la contraseña y cierra las otras sesiones. El móvil no la instala. Después bórrala, y repite.
- **«AVISO: la última que se aprobó en este PC es…».** GitHub dice que la publicada es otra, o ninguna. Es normal si aprobaste desde otro PC o la quitaste tú. Si no, no sigas.
- **Se publicó a mano, sin firma.** El móvil no la instala. Devuélvela a borrador con `gh release edit <tag> --draft=true` y apruébala.

Para comprobar una versión ya publicada: `go run ./cmd/release verificar <tag>`.

## Qué se reinicia en el móvil

Todas las apps y la pasarela son un mismo programa, `hs`, pero al instalar una versión solo se reinicia lo que en ella es distinto: su código, su puerto o sus variables. Lo demás sigue en marcha, y puede pasar meses con el `hs` de una versión anterior: **no es un error que una app diga una versión más vieja que la activa**.

- Se reinicia todo si cambia algo común (`platform/`, una dependencia, Go) o si el móvil no puede saber qué ha cambiado. La primera versión con `hs` también lo reinicia todo.
- Las apps que comparten proceso ([Las apps que van juntas](unidades.md)) se reinician todas en cuanto cambia una. El resumen de `aprobar` nombra solo la que cambia: si dice «gastos», se cortan unos segundos las trece.
- Dossier se reinicia siempre. Tailscale, solo si cambia su programa.
- También se reinicia lo que estaba parado o no respondía, y lo que lleve demasiadas versiones sin tocarse: el móvil no guarda más de cuatro.
- El motivo de cada reinicio está en el log del updater: `grep reinicia $PREFIX/var/log/sv/homeserver-updater/current`.

Para reiniciar una app a mano: desde el panel, o con `sv restart $PREFIX/var/service/<app>`. Las que van juntas, con `agenda`, y se reinician todas. Cómo apagar, sacar o retirar una, y qué hacer si juntas no van: [Las apps que van juntas](unidades.md).

## Volver atrás

- **La versión nueva no arranca:** no hagas nada, el móvil vuelve solo. Si lo que no funciona es su updater, ni siquiera la pone en marcha.
- **Arranca, pero algo va mal y corre prisa:** por SSH, en el móvil:

  ```
  ~/srv/current/bin/updater volver                    # enseña las que hay
  ~/srv/current/bin/updater volver <tag> el motivo    # vuelve a esa
  ```

  Solo valen las que ya están en el móvil. No instalará nada más hasta que publiques una versión más nueva. Nada se queda ejecutando la que dejas.
- **Sin prisa, o la versión buena ya no está en el móvil:** deshaz el cambio y despliega como siempre:

  ```
  git revert <commit>
  git push
  go run ./cmd/release aprobar
  ```

Publicar otra vez en GitHub una versión antigua no sirve: el móvil no instala nada anterior a lo que tiene.

Volver atrás cambia los programas, **no la base de datos**. Si una migración borró o cambió datos, hay que recuperarlos de una copia.

### El updater no funciona

El panel dice «El updater no da señales» o «El updater falla en todas las vueltas», o llega un aviso por Telegram. Las apps siguen, pero no hay despliegues, ni copias de seguridad, ni vuelta atrás automática. Por SSH, en el móvil:

1. Mira qué dice: `tail -n 50 $PREFIX/var/log/sv/homeserver-updater/current`. Si es la red o GitHub, se arregla solo.
2. Si no arranca, vuelve a otra versión **con el updater de esa otra**, no con el de `current`, que es el roto. PostgreSQL tiene que estar en marcha:

   ```
   ls ~/srv/releases
   ~/srv/releases/<otra>/bin/updater volver <otra> updater roto
   sync
   ```

   El `sync` es por si se va la luz justo después: los updaters de antes de juntar las apps no esperan a que sus cambios estén en el disco.

   Si el que estaba activo era anterior a esta orden, sigue en marcha aunque ya no sea el suyo: `sv restart $PREFIX/var/service/homeserver-updater`.

3. Las versiones anteriores a `updater volver` no conocen esa orden y **se quedarían en marcha como un segundo updater**: no las lances así. Si la única otra que hay es de esas, cambia el enlace a mano y reinicia todo. Este camino no se ha ensayado:

   ```
   ls -l ~/srv/current                                # apunta cuál es la rota
   echo <rota> >> ~/srv/state/bad                     # que no la vuelva a instalar
   ln -sfn releases/<otra> ~/srv/current
   cd $PREFIX/var/service
   for s in $(ls ~/srv/current/bin) dossier homeserver-updater; do [ -d $s ] && sv restart ./$s; done
   ```

   El bucle arranca también las apps que van dentro de `agenda`, que se quejan de que su puerto está ocupado. Lo ordena el updater al arrancar, y por eso va el último: necesita PostgreSQL en marcha.

Para saber si un updater funciona en el móvil sin cambiar nada: `<carpeta>/bin/updater comprobar`. Es lo que hace el móvil con cada versión nueva antes de instalarla. Arranca también, sin que hagan nada, todas las apps y servicios de esa versión, solas y juntas, y dice cuál falla.

## La app de Android

Va aparte: ni la instala el servidor ni pasa por `aprobar`. Se compila y se firma en tu PC, y se publica en GitHub en una release fija, `app`, de la que la baja el móvil desde `/descargas/`. Hacen falta un JDK y el SDK de Android, en `ANDROID_HOME` o en `~/Android`.

Las órdenes son nuevas: la primera vez, pon al día [la copia de la herramienta](#la-copia-de-la-herramienta).

### La clave (una sola vez)

```
& "$HOME\.homeserver\release.exe" app claves
```

Crea `app.p12` en `%USERPROFILE%\.homeserver`. La frase puede ser la de siempre si no lleva tildes, eñes ni signos raros. **Cópialo ese mismo día a las dos memorias USB**: sin él no se puede actualizar la app.

### Publicar una versión

```
& "$HOME\.homeserver\release.exe" app publicar
```

1. exige que no haya cambios sin commit, que estés en lo último de `main` y que el CI de Android haya acabado bien con ese código;
2. compila la app, en una copia aparte de ese commit;
3. te enseña la versión, el tamaño, los permisos (los nuevos, marcados) y los commits desde la publicada;
4. te pide la frase, la firma y comprueba que lleva tu certificado y el mismo que la publicada;
5. te pide un «sí» y la publica. La app dirá que hay una nueva, sin la lista de commits: esa es solo para ti.

Para mirar sin publicar, `-solo-comprobar`. Mira sobre todo los **permisos**: uno nuevo que no esperabas es motivo para parar. Si la subida se corta a medias, repite la orden: si la app ya está arriba, no la compila otra vez y solo sube `app.json`, que es lo que falta.

Si lo que cambia en la app necesita algo nuevo del servidor, despliega antes el servidor.

### Volver atrás

Android no deja bajar de versión. Se publica una más nueva con el código de antes:

```
git revert <commit>
git push
gh run watch                       # el CI de Android
& "$HOME\.homeserver\release.exe" app publicar
```

No borres la release `app` ni la quites de prerelease: la página de descargas apunta a ella, y como versión normal taparía la del servidor.

### Se ha perdido la clave, o la frase

Busca `app.p12` en las memorias USB. Si no aparece, no hay forma de actualizar la app que ya está instalada:

1. borra la release: `gh release delete app --cleanup-tag`;
2. aparta el `app.p12` que ya no se abre, si lo hay, crea otro con `app claves` y publica;
3. en cada móvil, desinstala la app, instala la nueva y vuelve a unirla a la cuenta. Lo que no se había mandado al servidor se pierde; lo demás está en él.

**Si alguien ha podido llevarse el fichero y sabe la frase**, puede hacer una app que Android tome por una actualización de la tuya, pero no ponerla en tu GitHub: haz lo mismo, y no instales la app de ningún otro sitio.

## No se puede entrar

Qué hacer en cada caso, también sin contraseñas ni códigos: [Las cuentas, y cómo volver a entrar](cuentas.md#no-se-puede-entrar).

## Las claves

Están en `%USERPROFILE%\.homeserver`, cifradas con tu frase de paso:

| Fichero | Para qué |
| --- | --- |
| `firma-actual.age` | firma los despliegues |
| `firma-siguiente.age` | la de repuesto; el móvil ya la acepta |
| `copias.age` | abre las copias de seguridad |
| `app.p12` | firma la app de Android ([La app de Android](#la-app-de-android)); se crea aparte |
| `claves-publicas.json` | las partes públicas; no es secreto |

### Crearlas (una sola vez)

```
go run ./cmd/release claves
```

Te pide una frase (cinco palabras sueltas van bien) y al acabar te dice qué hacer:

1. **Copia la carpeta entera a dos sitios fuera del PC**, por ejemplo dos memorias USB en casas distintas. La frase, en papel y aparte. Ten una a mano: para aprobar la versión que empieza a exigir firma, la herramienta te pide que la conectes y comprueba que es buena.
2. Pon las dos claves públicas en `platform/firma/claves.go` y en `deploy/termux/bootstrap.sh`, tal como salen en pantalla. Súbelo y apruébalo. **Desde que el móvil instale esa versión, exige tu firma.** La herramienta no te deja publicarla si no puedes firmar con esas claves.
3. Pega la clave pública de las copias (`age1…`) en el panel, en Copias. Si ya había otra, guarda su clave privada: abre las copias de antes.

Mientras `claves.go` esté vacío, todo funciona igual, pero se publica sin firma.

### La copia de la herramienta

`go run` ejecuta lo que haya en la carpeta del repositorio. Si acabas de bajar un cambio de otro (un `git pull`, una actualización de dependencias aceptada en GitHub), se ejecutaría antes de que lo mirases, y con la frase podría llevarse las claves. Por eso, al crear las claves se guardan con ellas `release.exe` y `copias.exe`, ya compiladas, y la frase solo se escribe ahí:

```
& "$HOME\.homeserver\release.exe" aprobar
& "$HOME\.homeserver\copias.exe" ensayo <copia>
```

No se actualizan solas. Cuando una versión que has aprobado cambie estas herramientas, `aprobar` lo dice al acabar: mira esos cambios y, si están bien, `go run ./cmd/release instalar`. También lo dice cuando cambia `go.mod`, porque las dos llevan dependencias.

**Antes de aprobar la primera versión con un solo programa (`hs`) hay que actualizarla**, porque la de antes no entiende el paquete y lo rechaza:

```
git pull
# mira qué cambia
git log -p -- cmd/release cmd/copias platform/firma platform/builds platform/seal go.mod go.sum
go run ./cmd/release instalar
& "$HOME\.homeserver\release.exe" aprobar -solo-comprobar
```

Al revés pasa lo mismo: para aprobar una versión que vuelva al código de antes de `hs`, `instalar` desde ese código.

**Lo que esto no evita:** si creas las claves o instalas la copia desde un código que ya era malicioso, no sirve de nada. Hazlo con la carpeta al día y sabiendo qué hay en ella.

### Una vez al mes

```
go run ./cmd/release ensayo-claves
```

Comprueba que te acuerdas de la frase y que las claves funcionan. No cambia nada.

### Cambiar la clave

Si has perdido `firma-actual.age` y no la tienes en ninguna copia, o cada cierto tiempo por prudencia:

```
go run ./cmd/release claves -rotar
```

La de repuesto pasa a ser la que firma y se crea otra de repuesto. Después:

1. pon las dos claves nuevas en `platform/firma/claves.go` y `deploy/termux/bootstrap.sh`, súbelo y apruébalo. El móvil lo acepta porque ya conocía la de repuesto;
2. sustituye las copias de la carpeta que tienes fuera del PC.

No rotes otra vez hasta que el móvil haya instalado esa versión.

**Si alguien ha podido llevarse la carpeta y sabe la frase**, tiene las dos claves de firma: rota, despliega, espera a que el móvil la instale, rota otra vez y vuelve a desplegar. Así ninguna de las que tiene sirve. También puede abrir las copias de seguridad que consiga, y la clave de las copias y la frase no cambian al rotar.

### Se han perdido todas las claves, o la frase

Primero busca la carpeta en las dos copias de fuera y cópiala a `%USERPROFILE%\.homeserver`. Con eso basta si recuerdas la frase.

Si no hay forma, las claves nuevas no las conoce el móvil y no aceptará nada firmado con ellas. Hay que instalar una versión a mano, por SSH. **Este camino no se ha ensayado; hazlo con calma y con una copia de seguridad del día.**

1. En el PC, cambia el nombre de la carpeta `.homeserver` (no la borres) y crea claves nuevas con `go run ./cmd/release claves`. Pega la nueva clave de las copias en el panel.
2. Pon las públicas en los dos ficheros y súbelo a `main`.
3. `go run ./cmd/release aprobar -solo-comprobar`. Tiene que decir que todo cuadra. No se puede firmar: la versión del móvil no conoce tus claves.
4. Descarga ese borrador y mira la huella del paquete:

   ```
   gh release download <tag> --pattern homeserver_android_arm64.tar.gz
   Get-FileHash homeserver_android_arm64.tar.gz
   ```

5. Llévalo al móvil con `scp` y, en el móvil, comprueba que `sha256sum` da lo mismo. Después:

   ```
   mkdir ~/srv/releases/<tag>
   tar -xzf homeserver_android_arm64.tar.gz -C ~/srv/releases/<tag>
   ~/srv/current/bin/updater volver <tag> claves nuevas
   ```

   Si dice que el updater de esa versión no funciona, no insistas: sigue la que había. Si trae una app nueva, su base de datos se prepara sola.

6. En el PC, para que la siguiente se compare con esta: `gh release edit <tag> --draft=false --latest`. No lleva firma, así que **la siguiente, y solo esa**, se aprueba con `aprobar -publicada-sin-firma "claves nuevas tras perderlas"`. Desde ahí se despliega como siempre.

Las copias de seguridad hechas con la clave perdida no se pueden abrir. Haz una nueva en cuanto hayas cambiado la clave en el panel.

## Para quien toque el código

- **Migraciones.** La primera línea dice su clase, y sale en el resumen antes de aprobar:

  ```sql
  -- clase: expand
  ```

  `expand` añade y la versión anterior sigue funcionando; `data` reescribe datos; `contract` borra o restringe. Una migración ya desplegada no se toca, ni para ponerle la clase.
- **`release.json`** lo escribe CI con `go run ./cmd/release manifiesto`; el formato está en `platform/firma`. Un campo desconocido se rechaza, así que para añadir uno hay que desplegar antes un updater que lo entienda; `aprobar` no deja publicarlo si no.
- **`builds.json`** va dentro del paquete y lo calcula `cmd/release/builds.go`. Si cambias lo que entra en una huella, cambia también `recetaBuilds`: con la siguiente versión se reinicia todo, y para aprobarla hay que actualizar antes la copia de la herramienta. Si CI y tu PC no dan lo mismo, compara `go run ./cmd/release builds -detalle <programa>` en los dos.
- **Compilación.** `cmd/release/compilar.go` repite las opciones de `deploy/build.sh` en vez de llamarlo, para no ejecutar en el PC nada del commit que se está comprobando. Si cambian en un sitio, hay que cambiarlas en el otro; un test avisa.
