-- clase: expand
-- Con qué se da por hecho la tarea de un aviso, desde la propia notificación. En claro: es un
-- identificador de la app y no dice nada de la tarea. NULL es que no se puede, y así quedan
-- los que escriba la versión anterior.
ALTER TABLE notices ADD COLUMN done_ref text;
