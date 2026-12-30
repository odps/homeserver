-- clase: expand
-- Para las operaciones (platform/ops): identificadores que valen fuera de la base (api_id; uid
-- ya es el del iCalendar), un número que cambia con cada cambio (rev), qué ha cambiado
-- (changes), peticiones que se pueden repetir (idempotency) y lo que falta por confirmar
-- (confirmations, vacía mientras no haya operaciones para el asistente). No toca lo cifrado ni
-- las etag, y la versión anterior sigue leyendo y escribiendo: lo que no conoce lo ponen los
-- valores por defecto y los disparadores.
--
-- En claro, solo ids, dueños, horas y qué operación. Conservación: una línea de changes,
-- mientras viva su fila y 90 días después de borrada; idempotency, 30 días; confirmations, un
-- día. Todo se va con su dueño.

CREATE SEQUENCE change_seq;

-- Una línea por fila viva y una por fila borrada: no es un historial.
CREATE TABLE changes (
    owner     text NOT NULL REFERENCES users ON DELETE CASCADE,
    entity_id uuid NOT NULL,                  -- el api_id de la fila
    entity    text NOT NULL,                  -- object
    seq       bigint NOT NULL,                -- el rev de la fila
    deleted   boolean NOT NULL,
    at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (owner, entity_id)
);
CREATE INDEX changes_seq ON changes (owner, seq);

-- El mayor seq de las líneas de filas borradas que ya se han tirado.
CREATE TABLE sync_floor (
    owner text PRIMARY KEY REFERENCES users ON DELETE CASCADE,
    seq   bigint NOT NULL
);

-- Lo que se contestó a cada clave, para contestar lo mismo si la petición se repite.
CREATE TABLE idempotency (
    owner      text NOT NULL REFERENCES users ON DELETE CASCADE,
    key        text NOT NULL,
    op         text NOT NULL,
    req_token  bigint NOT NULL,               -- huella con clave de la petición
    created_at timestamptz NOT NULL,
    sealed     bytea NOT NULL,                -- la respuesta
    PRIMARY KEY (owner, key)
);
CREATE INDEX idempotency_age ON idempotency (created_at);

CREATE TABLE confirmations (
    id         text PRIMARY KEY,
    owner      text NOT NULL REFERENCES users ON DELETE CASCADE,
    op         text NOT NULL,
    created_at timestamptz NOT NULL,
    done_at    timestamptz,
    sealed     bytea NOT NULL
);
CREATE INDEX confirmations_owner ON confirmations (owner);

-- BEFORE da el rev; AFTER, cuando la fila es la definitiva, lo apunta en changes. El dueño
-- está en el calendario. El candado hace que sus números se confirmen en orden; quien escribe
-- (store.go) ya lo ha tomado. Al borrar a una persona ya no hay calendario, y no apunta nada.
CREATE FUNCTION note_change() RETURNS trigger LANGUAGE plpgsql SET search_path FROM CURRENT AS $$
DECLARE
    r record;
    who text;
BEGIN
    IF TG_OP = 'DELETE' THEN r := OLD; ELSE r := NEW; END IF;
    SELECT owner INTO who FROM collections WHERE id = r.collection_id;
    IF TG_WHEN = 'BEFORE' OR TG_OP = 'DELETE' THEN
        PERFORM pg_advisory_xact_lock(hashtextextended(TG_TABLE_SCHEMA || '|' || who, 0));
        r.rev := nextval('change_seq');
    END IF;
    IF TG_WHEN = 'BEFORE' THEN
        RETURN r;
    END IF;
    INSERT INTO changes (owner, entity_id, entity, seq, deleted)
        SELECT username, r.api_id, TG_ARGV[0], r.rev, TG_OP = 'DELETE' FROM users WHERE username = who
        ON CONFLICT (owner, entity_id) DO UPDATE SET seq = excluded.seq, deleted = excluded.deleted, at = now();
    RETURN NULL;
END $$;

-- Solo al cambiar la etag, que es cambiar el contenido: que salte un aviso (next_alarm_at) no
-- es un cambio, y daría por pisado lo que se haya editado sin red.
ALTER TABLE objects ADD COLUMN api_id uuid NOT NULL DEFAULT uuidv7(), ADD COLUMN rev bigint NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX objects_api_id ON objects (api_id);
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE OF etag ON objects FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR DELETE OR UPDATE OF etag ON objects FOR EACH ROW EXECUTE FUNCTION note_change('object');

-- Con los disparadores puestos, lo que ya había entra en changes.
UPDATE objects SET etag = etag;
