package entreno

// Formato de intercambio: un fichero JSON (o su versión en texto) para pasar planes e historial
// entre la app y cualquier asistente. Un plan nunca apunta series hechas; son tipos distintos.
const (
	formatName    = "entreno"
	formatVersion = 1
	formatPlan    = "plan"
	formatHistory = "historial"
)
