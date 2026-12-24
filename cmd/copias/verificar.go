package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"filippo.io/age"

	"homeserver/cmd/copias/formato"
)

// verificar es el nivel 2: la copia y sus objetos son los que salieron del móvil
// y, si se dan claves, la cabecera se abre. No descifra el contenido ni necesita
// la clave, así que se puede hacer cada vez que se recoge.
func verificar(ctx context.Context, ruta, objetos string, ids []age.Identity) (string, error) {
	indice, err := formato.LeerIndice(ruta)
	antigua := errors.Is(err, os.ErrNotExist)
	if err != nil && !antigua {
		return "", err
	}
	if antigua && len(ids) == 0 {
		return "", errors.New("es de las de antes, sin índice: sin -clave no hay con qué comprobarla")
	}
	hecho := "sin índice (es de las de antes)"
	if !antigua {
		if indice.Archivo != filepath.Base(ruta) {
			return "", fmt.Errorf("el índice es de otra copia (%s)", indice.Archivo)
		}
		if err := comparar(ctx, ruta, indice.Suma); err != nil {
			return "", err
		}
		faltan := 0
		for _, o := range indice.Objetos {
			err := comparar(ctx, filepath.Join(objetos, o.Nombre), o.Suma)
			if errors.Is(err, os.ErrNotExist) {
				faltan++
			} else if err != nil {
				return "", fmt.Errorf("objeto %s: %w", o.Nombre, err)
			}
		}
		if faltan > 0 {
			return "", fmt.Errorf("faltan %d de %d objetos en %s", faltan, len(indice.Objetos), objetos)
		}
		hecho = fmt.Sprintf("correcta, con sus %d objetos", len(indice.Objetos))
	}
	if len(ids) == 0 {
		return hecho + "; sin clave, no se ha probado a abrirla", nil
	}
	f, err := os.Open(ruta)
	if err != nil {
		return "", err
	}
	defer f.Close()
	dec, err := age.Decrypt(bufio.NewReader(f), ids...)
	if err != nil {
		return "", fmt.Errorf("no se puede descifrar (¿otra clave?): %w", err)
	}
	// El primer bloque: la cabecera de age solo dice que la clave es la suya.
	if _, err := io.ReadFull(dec, make([]byte, 1)); err != nil {
		return "", fmt.Errorf("copia dañada: %w", err)
	}
	return hecho + "; se abre con la clave", nil
}

// comparar comprueba el tamaño y el SHA-256 de un fichero.
func comparar(ctx context.Context, ruta string, quiere formato.Suma) error {
	f, err := os.Open(ruta)
	if err != nil {
		return err
	}
	defer f.Close()
	suma, err := copiarA("", "", ctxReader{ctx, f}, io.Discard)
	if err != nil {
		return err
	}
	if suma != quiere {
		return errors.New("no es la que salió del móvil: el SHA-256 no cuadra")
	}
	return nil
}
