# Desplegar

Subir código a `main` no cambia nada en el móvil. CI deja una versión en **borrador** y espera a que tú la apruebes en tu PC. Aprobar es firmar: el móvil no instala nada que no lleve tu firma, aunque alguien entre en GitHub.

Todas las órdenes se escriben en PowerShell o Terminal de Windows, dentro de la carpeta del repositorio. Hacen falta Go, git y `gh` con la sesión iniciada (`gh auth status`).

## Desplegar una versión

```
go run ./cmd/release aprobar
```

Coge el último borrador y:

1. lo descarga y mira que los ficheros sean los que dice `release.json`;
2. comprueba que el commit está en `main` y que el paquete no lleva nada de más;
3. vuelve a compilar los programas en tu PC y compara: tienen que salir idénticos;
4. te enseña qué cambia: commits, base de datos, qué se reinicia;
5. te pide la frase de paso y un «sí», y publica.

El móvil la instala en unos minutos y, si algo no responde, vuelve solo a la anterior. El resultado sale en el panel, en Despliegues.

Para mirar sin publicar: `go run ./cmd/release aprobar -solo-comprobar`. Para un borrador concreto, añade su nombre: `aprobar v20260102.030405-abcdef0`.

### Qué mirar antes de decir «sí»

- **Los commits.** ¿Los reconoces todos? Es lo único que la herramienta no puede saber por ti.
- **Base de datos.**
  - «añade»: se puede volver atrás sin problema.
  - «REESCRIBE DATOS», «BORRA O RESTRINGE» o «sin clase»: volver a la versión anterior no lo deshace. Comprueba antes que hay una copia de seguridad de hoy (panel, Copias).
- **«Ese commit no está en ninguna rama de este PC».** Alguien lo ha subido desde otro sitio. Si no has sido tú, no sigas.
- **«Cambia quién puede aprobar despliegues».** Solo tiene que salir cuando cambias tú las claves.

### Si no cuadra

- **«Los binarios del borrador no salen de este código».** CI ha compilado otra cosa. No lo publiques: sube un commit cualquiera para que CI haga otro borrador y, si vuelve a pasar, hay que averiguar por qué. La opción `-aunque-no-cuadre "el motivo"` existe para cuando ya se sabe la causa y es inofensiva; el motivo queda apuntado en `%USERPROFILE%\.homeserver\aprobaciones.log`.
- **«No se ha podido compilar aquí».** Suele ser que no hay conexión para bajar Go o una dependencia. Repite la orden.
- **«El borrador no tiene release.json».** Es de antes de que hubiera firmas, o CI no terminó. Sube otro commit.
- **Se publicó a mano, sin firma.** El móvil no la instala. Devuélvela a borrador con `gh release edit <tag> --draft=true` y apruébala.

Para comprobar una versión ya publicada: `go run ./cmd/release verificar <tag>`.

## Volver atrás

- **La versión nueva no arranca:** no hagas nada, el móvil vuelve solo.
- **Arranca, pero algo va mal y corre prisa:** por SSH, en el móvil:

  ```
  ~/srv/current/bin/updater volver                    # enseña las que hay
  ~/srv/current/bin/updater volver <tag> el motivo    # vuelve a esa
  ```

  Solo valen las que ya están en el móvil. No instalará nada más hasta que publiques una versión más nueva.
- **Sin prisa, o la versión buena ya no está en el móvil:** deshaz el cambio y despliega como siempre:

  ```
  git revert <commit>
  git push
  go run ./cmd/release aprobar
  ```

Publicar otra vez en GitHub una versión antigua no sirve: el móvil no instala nada anterior a lo que tiene.

Volver atrás cambia los programas, **no la base de datos**. Si una migración borró o cambió datos, hay que recuperarlos de una copia.

## Las claves

Están en `%USERPROFILE%\.homeserver`, cifradas con tu frase de paso:

| Fichero | Para qué |
| --- | --- |
| `firma-actual.age` | firma los despliegues |
| `firma-siguiente.age` | la de repuesto; el móvil ya la acepta |
| `copias.age` | abre las copias de seguridad |
| `claves-publicas.json` | las partes públicas; no es secreto |

### Crearlas (una sola vez)

```
go run ./cmd/release claves
```

Te pide una frase (cinco palabras sueltas van bien) y al acabar te dice qué hacer:

1. **Copia la carpeta entera a dos sitios fuera del PC**, por ejemplo dos memorias USB en casas distintas. La frase, en papel y aparte.
2. Pon las dos claves públicas en `platform/firma/claves.go` y en `deploy/termux/bootstrap.sh`, tal como salen en pantalla. Súbelo y apruébalo. **Desde que el móvil instale esa versión, exige tu firma.** La herramienta no te deja publicarla si no puedes firmar con esas claves.
3. Pega la clave pública de las copias (`age1…`) en el panel, en Copias. Si ya había otra, guarda su clave privada: abre las copias de antes.

Mientras `claves.go` esté vacío, todo funciona igual, pero se publica sin firma.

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

6. En el PC, para que la siguiente se compare con esta: `gh release edit <tag> --draft=false --latest`. Desde ahí se despliega como siempre.

Las copias de seguridad hechas con la clave perdida no se pueden abrir. Haz una nueva en cuanto hayas cambiado la clave en el panel.

## Para quien toque el código

- **Migraciones.** La primera línea dice su clase, y sale en el resumen antes de aprobar:

  ```sql
  -- clase: expand
  ```

  `expand` añade y la versión anterior sigue funcionando; `data` reescribe datos; `contract` borra o restringe. Una migración ya desplegada no se toca, ni para ponerle la clase.
- **`release.json`** lo escribe CI con `go run ./cmd/release manifiesto`; el formato está en `platform/firma`. Un campo desconocido se rechaza, así que para añadir uno hay que desplegar antes un updater que lo entienda.
- **Compilación.** `cmd/release/compilar.go` repite las opciones de `deploy/build.sh` en vez de llamarlo, para no ejecutar en el PC nada del commit que se está comprobando. Si cambian en un sitio, hay que cambiarlas en el otro; un test avisa.
