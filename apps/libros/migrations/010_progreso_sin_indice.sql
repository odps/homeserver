-- Este índice no lo usa ninguna consulta (todas buscan por libro y persona, con
-- la clave primaria) y al ir sobre updated_at obligaba a escribir en los
-- índices cada vez que se guarda la posición de lectura.
DROP INDEX IF EXISTS progress_recent;
