package app

import "time"

// Nap es cuánto dormir hasta lo siguiente que toca en una tarea de fondo: como
// mucho 15 minutos, por si el móvil se suspende o cambia de hora mientras tanto
// (si al despertar no toca nada, la tarea no debe leer la base de datos: así el
// pool puede cerrar la conexión), y al menos uno, por si algo ha fallado.
func Nap(d time.Duration) time.Duration { return min(max(d, time.Minute), 15*time.Minute) }
