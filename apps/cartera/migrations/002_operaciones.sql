-- clase: expand
-- Para las operaciones (platform/ops), que usa la app del móvil: identificadores que valen
-- fuera de la base (uid) y un número que cambia con cada cambio (rev) en los activos y las
-- alertas, qué ha cambiado (changes) y peticiones que se pueden repetir (idempotency). Ni las
-- operaciones apuntadas ni los precios salen con id, y no lo necesitan. confirmations es del
-- motor y aquí se queda vacía: nada de esto se ofrece al asistente. No toca lo cifrado, y la
-- versión anterior sigue leyendo y escribiendo: lo que no conoce lo ponen los valores por
-- defecto y los disparadores.
--
-- En claro, solo ids, dueños, horas, qué clase de cosa es y qué operación. Conservación: una
-- línea de changes, mientras viva su fila y 90 días después de borrada; idempotency, 30 días;
-- confirmations, un día.

CREATE SEQUENCE change_seq;

-- Una línea por fila viva y una por fila borrada: no es un historial.
CREATE TABLE changes (
    owner     text NOT NULL,
    entity_id uuid NOT NULL,                  -- el uid de la fila
    entity    text NOT NULL,                  -- asset o alert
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

ALTER TABLE assets ADD COLUMN uid uuid NOT NULL DEFAULT uuidv7(), ADD COLUMN rev bigint NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX assets_uid ON assets (uid);
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON assets FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON assets FOR EACH ROW EXECUTE FUNCTION note_change('asset');

ALTER TABLE alerts ADD COLUMN uid uuid NOT NULL DEFAULT uuidv7(), ADD COLUMN rev bigint NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX alerts_uid ON alerts (uid);
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON alerts FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON alerts FOR EACH ROW EXECUTE FUNCTION note_change('alert');

-- Con los disparadores puestos, lo que ya había entra en changes.
UPDATE assets SET rev = 0;
UPDATE alerts SET rev = 0;
