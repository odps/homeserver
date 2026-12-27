-- Apuntes. Cada persona ve solo los suyos. Lo que escribe va cifrado (platform/seal); en
-- claro solo el dueño, los ids y cuándo se creó.
--
-- Conservación: hasta que la persona los borra.
CREATE TABLE items (
    id         bigserial PRIMARY KEY,
    uid        uuid NOT NULL DEFAULT uuidv7() UNIQUE, -- el id de fuera: la API, el asistente
    rev        bigint NOT NULL DEFAULT 0,             -- cambia con cada cambio
    owner      text NOT NULL,
    created_at timestamptz NOT NULL,
    sealed     bytea NOT NULL        -- título y nota
);
CREATE INDEX items_owner ON items (owner, id);

-- Lo de las operaciones (platform/ops), igual en todas las apps: qué ha cambiado desde la
-- última vez (changes), peticiones que se pueden repetir (idempotency) y lo que falta por
-- confirmar (confirmations).
--
-- En claro, solo ids, dueños, horas, qué clase de cosa es y qué operación. Conservación: una
-- línea de changes, mientras viva su fila y 90 días después de borrada; idempotency, 30 días;
-- confirmations, un día.

CREATE SEQUENCE change_seq;

-- Una línea por fila viva y una por fila borrada: no es un historial. Un cliente pide lo que
-- tenga un seq mayor que el último que vio.
CREATE TABLE changes (
    owner     text NOT NULL,
    entity_id uuid NOT NULL,                  -- el uid de la fila
    entity    text NOT NULL,                  -- item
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

-- Lo que ha pedido el asistente y espera a que la persona pulse el botón.
CREATE TABLE confirmations (
    id         text PRIMARY KEY,              -- el código del botón
    owner      text NOT NULL,
    op         text NOT NULL,
    created_at timestamptz NOT NULL,
    done_at    timestamptz,
    sealed     bytea NOT NULL                 -- qué se pidió, qué se le preguntó y el rev de la fila
);
CREATE INDEX confirmations_owner ON confirmations (owner);

-- Van dos disparadores en cada tabla que sale en changes. BEFORE da el rev; AFTER, cuando la
-- fila es la definitiva, lo apunta: en un INSERT … ON CONFLICT, el BEFORE ve una fila que
-- quizá no llegue a existir. El candado del dueño hace que sus números se confirmen en orden:
-- sin él, quien pregunta podría saltarse un cambio con un número menor que aún no se había
-- confirmado.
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

CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON items FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON items FOR EACH ROW EXECUTE FUNCTION note_change('item');
