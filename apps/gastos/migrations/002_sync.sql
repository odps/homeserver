-- clase: expand
-- Para las operaciones (platform/ops): identificadores que valen fuera de la base (uid), un
-- número que cambia con cada cambio (rev), qué ha cambiado desde la última vez (changes),
-- peticiones que se pueden repetir (idempotency) y lo que falta por confirmar
-- (confirmations). No toca lo cifrado, y la versión anterior sigue leyendo y escribiendo:
-- lo que no conoce lo ponen los valores por defecto y los disparadores.
--
-- En claro, solo ids, dueños, horas, qué clase de cosa es y qué operación. Conservación: una
-- línea de changes, mientras viva su fila y 90 días después de borrada; idempotency, 30 días;
-- confirmations, un día. Todo se va con su dueño.

CREATE SEQUENCE change_seq;

-- Una línea por fila viva y una por fila borrada: no es un historial. Un cliente pide lo que
-- tenga un seq mayor que el último que vio.
CREATE TABLE changes (
    owner     text NOT NULL REFERENCES owners ON DELETE CASCADE,
    entity_id uuid NOT NULL,                  -- el uid de la fila
    entity    text NOT NULL,                  -- category, rule, movement o subscription
    seq       bigint NOT NULL,                -- el rev de la fila
    deleted   boolean NOT NULL,
    at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (owner, entity_id)
);
CREATE INDEX changes_seq ON changes (owner, seq);

-- El mayor seq de las líneas de filas borradas que ya se han tirado: quien se quedó antes
-- tiene que empezar de cero.
CREATE TABLE sync_floor (
    owner text PRIMARY KEY REFERENCES owners ON DELETE CASCADE,
    seq   bigint NOT NULL
);

-- Lo que se contestó a cada clave, para contestar lo mismo si la petición se repite.
CREATE TABLE idempotency (
    owner      text NOT NULL REFERENCES owners ON DELETE CASCADE,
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
    owner      text NOT NULL REFERENCES owners ON DELETE CASCADE,
    op         text NOT NULL,
    created_at timestamptz NOT NULL,
    done_at    timestamptz,
    sealed     bytea NOT NULL                 -- qué se pidió, qué se le preguntó y el rev de la fila
);
CREATE INDEX confirmations_owner ON confirmations (owner);

-- Van dos disparadores por tabla. BEFORE da el rev; AFTER, cuando la fila es la definitiva, lo
-- apunta en changes: en un INSERT … ON CONFLICT, el BEFORE ve una fila que quizá no llegue a
-- existir. El candado del dueño hace que sus números se confirmen en orden: sin él, quien
-- pregunta podría saltarse un cambio con un número menor que aún no se había confirmado. Al
-- borrar a una persona, la cascada no apunta nada: ya no está en owners.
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
        SELECT o.owner, r.uid, TG_ARGV[0], r.rev, TG_OP = 'DELETE' FROM owners o WHERE o.owner = r.owner
        ON CONFLICT (owner, entity_id) DO UPDATE SET seq = excluded.seq, deleted = excluded.deleted, at = now();
    RETURN NULL;
END $$;

ALTER TABLE categories ADD COLUMN uid uuid NOT NULL DEFAULT uuidv7(), ADD COLUMN rev bigint NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX categories_uid ON categories (uid);
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON categories FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON categories FOR EACH ROW EXECUTE FUNCTION note_change('category');

ALTER TABLE rules ADD COLUMN uid uuid NOT NULL DEFAULT uuidv7(), ADD COLUMN rev bigint NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX rules_uid ON rules (uid);
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON rules FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON rules FOR EACH ROW EXECUTE FUNCTION note_change('rule');

ALTER TABLE movements ADD COLUMN uid uuid NOT NULL DEFAULT uuidv7(), ADD COLUMN rev bigint NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX movements_uid ON movements (uid);
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON movements FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON movements FOR EACH ROW EXECUTE FUNCTION note_change('movement');

ALTER TABLE subscriptions ADD COLUMN uid uuid NOT NULL DEFAULT uuidv7(), ADD COLUMN rev bigint NOT NULL DEFAULT 0;
CREATE UNIQUE INDEX subscriptions_uid ON subscriptions (uid);
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON subscriptions FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON subscriptions FOR EACH ROW EXECUTE FUNCTION note_change('subscription');

-- Con todos los disparadores puestos, las filas que ya había entran en changes.
UPDATE categories SET rev = 0;
UPDATE rules SET rev = 0;
UPDATE movements SET rev = 0;
UPDATE subscriptions SET rev = 0;
