-- clase: expand
-- Para las operaciones (platform/ops), que usa la app del móvil: la hora en que se termina una
-- sesión, identificadores que valen fuera de la base (uid), un número que cambia con cada
-- cambio (rev), qué ha cambiado desde la última vez (changes) y peticiones que se pueden
-- repetir (idempotency). confirmations es del motor y aquí se queda vacía: las operaciones no
-- se ofrecen al asistente. No toca lo cifrado, y la versión anterior sigue leyendo y
-- escribiendo: lo que no conoce lo ponen los valores por defecto y los disparadores.
--
-- En claro, solo ids, dueños, horas, qué clase de cosa es y qué operación. Conservación: una
-- línea de changes, mientras viva su fila y 90 días después de borrada; idempotency, 30 días;
-- confirmations, un día.

ALTER TABLE sessions ADD COLUMN finished_at timestamptz; -- como started_at; vacío, sin terminar

CREATE SEQUENCE change_seq;

-- Una línea por fila viva y una por fila borrada: no es un historial. De aquí sale si lo que
-- vio un cliente sigue valiendo (ETag).
CREATE TABLE changes (
    owner     text NOT NULL,
    entity_id uuid NOT NULL,                  -- el uid de la fila
    entity    text NOT NULL,                  -- routine, session, entry, custom o body
    seq       bigint NOT NULL,                -- el rev de la fila
    deleted   boolean NOT NULL,
    at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (owner, entity_id)
);
CREATE INDEX changes_seq ON changes (owner, seq);

-- El mayor seq de las líneas de filas borradas que ya se han tirado: quien se quedó antes
-- tiene que empezar de cero.
CREATE TABLE sync_floor (
    owner text PRIMARY KEY,
    seq   bigint NOT NULL
);

-- Lo que se contestó a cada clave, para contestar lo mismo si la petición se repite.
CREATE TABLE idempotency (
    owner      text NOT NULL,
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
    owner      text NOT NULL,
    op         text NOT NULL,
    created_at timestamptz NOT NULL,
    done_at    timestamptz,
    sealed     bytea NOT NULL
);

-- Van dos disparadores por tabla. BEFORE da el rev; AFTER, cuando la fila es la definitiva, lo
-- apunta en changes. El candado del dueño hace que sus números se confirmen en orden: sin él,
-- quien pregunta podría saltarse un cambio con un número menor que aún no se había confirmado.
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

-- Las tablas de las que sale lo que ve la app; las demás (comida, cardio, fotos), no.
ALTER TABLE routines ADD COLUMN uid uuid NOT NULL DEFAULT uuidv7(), ADD COLUMN rev bigint NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX routines_uid ON routines (uid);
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON routines FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON routines FOR EACH ROW EXECUTE FUNCTION note_change('routine');

ALTER TABLE sessions ADD COLUMN uid uuid NOT NULL DEFAULT uuidv7(), ADD COLUMN rev bigint NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX sessions_uid ON sessions (uid);
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON sessions FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON sessions FOR EACH ROW EXECUTE FUNCTION note_change('session');

ALTER TABLE entries ADD COLUMN uid uuid NOT NULL DEFAULT uuidv7(), ADD COLUMN rev bigint NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX entries_uid ON entries (uid);
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON entries FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON entries FOR EACH ROW EXECUTE FUNCTION note_change('entry');

ALTER TABLE custom_exercises ADD COLUMN uid uuid NOT NULL DEFAULT uuidv7(), ADD COLUMN rev bigint NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX custom_exercises_uid ON custom_exercises (uid);
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON custom_exercises FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON custom_exercises FOR EACH ROW EXECUTE FUNCTION note_change('custom');

ALTER TABLE body_logs ADD COLUMN uid uuid NOT NULL DEFAULT uuidv7(), ADD COLUMN rev bigint NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX body_logs_uid ON body_logs (uid);
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON body_logs FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON body_logs FOR EACH ROW EXECUTE FUNCTION note_change('body');

-- Con los disparadores puestos, las filas que ya había entran en changes.
UPDATE routines SET rev = 0;
UPDATE sessions SET rev = 0;
UPDATE entries SET rev = 0;
UPDATE custom_exercises SET rev = 0;
UPDATE body_logs SET rev = 0;
