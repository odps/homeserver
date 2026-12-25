package main

import (
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

// otroDiscoFisico dice si dos carpetas están en discos distintos de verdad: dos letras
// pueden ser particiones del mismo, y se perderían a la vez. Si no se puede saber
// (una letra hecha con subst), dice que no.
func otroDiscoFisico(a, b string) bool {
	va, vb := filepath.VolumeName(a), filepath.VolumeName(b)
	if strings.EqualFold(va, vb) {
		return false
	}
	if deRed(va) != deRed(vb) {
		return true // una en este PC y la otra en otro equipo
	}
	da, erra := numeroDisco(va)
	db, errb := numeroDisco(vb)
	return erra == nil && errb == nil && da != db
}

var getDriveType = syscall.NewLazyDLL("kernel32.dll").NewProc("GetDriveTypeW")

// deRed dice si un volumen (C:, \\equipo\carpeta) está en otro equipo.
func deRed(vol string) bool {
	const remota = 4 // DRIVE_REMOTE
	p, err := syscall.UTF16PtrFromString(vol + `\`)
	if err != nil {
		return false
	}
	t, _, _ := getDriveType.Call(uintptr(unsafe.Pointer(p)))
	return t == remota
}

// disco es STORAGE_DEVICE_NUMBER sin la partición.
type disco struct{ tipo, numero uint32 }

// numeroDisco pregunta a Windows en qué disco está la unidad vol. No hace falta ser
// administrador: se abre sin permiso para leer nada.
func numeroDisco(vol string) (disco, error) {
	const ioctlStorageGetDeviceNumber = 0x2D1080
	p, err := syscall.UTF16PtrFromString(`\\.\` + vol)
	if err != nil {
		return disco{}, err
	}
	h, err := syscall.CreateFile(p, 0, syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE, nil, syscall.OPEN_EXISTING, 0, 0)
	if err != nil {
		return disco{}, err
	}
	defer syscall.CloseHandle(h)
	var out struct {
		disco
		particion uint32
	}
	var n uint32
	err = syscall.DeviceIoControl(h, ioctlStorageGetDeviceNumber, nil, 0, (*byte)(unsafe.Pointer(&out)), uint32(unsafe.Sizeof(out)), &n, nil)
	return out.disco, err
}
