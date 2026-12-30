-- clase: expand
-- Para que la app del móvil vea los artículos y los cambie: un identificador que vale fuera de
-- la base (uid), un número que cambia con cada cambio (rev) y su línea en changes, de la que
-- sale si hay algo nuevo (ETag). No toca lo cifrado, y la versión anterior sigue leyendo y
-- escribiendo: lo que no conoce lo ponen los valores por defecto y los disparadores.
--
-- En claro, solo ids, dueños y horas. Conservación: una línea de changes, mientras viva su
-- artículo y 90 días después de borrado.

CREATE SEQUENCE change_seq;
CREATE INDEX changes_seq ON changes (owner, seq);

-- Van dos disparadores. BEFORE da el rev; AFTER, cuando la fila es la definitiva, lo apunta en
-- changes: en un INSERT … ON CONFLICT, el BEFORE ve una fila que quizá no llegue a existir. El
-- candado del dueño hace que sus números se confirmen en orden: sin él, quien pregunta podría
-- saltarse un cambio con un número menor que aún no se había confirmado.
CREATE FUNCTION note_change() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
DECLARE
    r record;
BEGIN
    IF TG_OP = 'DELETE' THEN r := OLD; ELSE r := NEW; END IF;
    IF TG_WHEN = 'BEFORE' OR TG_OP = 'DELETE' THEN
        PERFORM pg_advisory_xact_lock(hashtextextended(TG_TABLE_SCHEMA || '|' || r.owner, 0));
        r.rev := nextval('change_seq');
    END IF;
    IF TG_WHEN = 'BEFORE' THEN
        RETURN r;
    END IF;
    INSERT INTO changes (owner, entity_id, entity, seq, deleted)
        VALUES (r.owner, r.uid, TG_ARGV[0], r.rev, TG_OP = 'DELETE')
        ON CONFLICT (owner, entity_id) DO UPDATE SET seq = excluded.seq, deleted = excluded.deleted, at = now();
    RETURN NULL;
END $$;

ALTER TABLE articles ADD COLUMN uid uuid NOT NULL DEFAULT uuidv7(), ADD COLUMN rev bigint NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX articles_uid ON articles (uid);
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON articles FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON articles FOR EACH ROW EXECUTE FUNCTION note_change('item');

-- Con los disparadores puestos, los artículos que ya había entran en changes.
UPDATE articles SET rev = 0;
