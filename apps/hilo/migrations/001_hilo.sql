-- clase: expand
-- Hilo. Cada persona ve solo lo suyo. Lo que se lee dice lo que le interesa a alguien, así que
-- las preguntas, los caminos, las lecturas y lo que opina van cifrados (platform/seal). En claro,
-- solo lo que hace falta para decidir qué toca: fechas, estados, números de paso, ids y cuánto
-- se ha gastado.
--
-- Conservación: las madrigueras, hasta que la persona las borra; las puertas, un año (sirven para
-- no repetirlas), y de la de una madriguera borrada, solo el tema; el gasto, dos años; un trabajo y
-- sus borradores, hasta que acaba (y los borradores del que no sale o no se puede pagar, 30 días).

CREATE TABLE people (
    owner        text PRIMARY KEY,
    uid          uuid NOT NULL DEFAULT uuidv7() UNIQUE, -- el id de fuera, el de sus ajustes
    rev          bigint NOT NULL DEFAULT 0,             -- cambia con cada cambio
    created_at   timestamptz NOT NULL,
    started_at   timestamptz,                           -- cuándo pulsó «Empezar»: antes no se gasta nada
    cap_cents    bigint NOT NULL DEFAULT 4000 CHECK (cap_cents BETWEEN 0 AND 10000), -- al mes
    prev_cap_cents bigint NOT NULL DEFAULT 4000 CHECK (prev_cap_cents BETWEEN 1 AND 10000), -- el último que no era 0: el que se propone al volver a escribir
    etag         bigint NOT NULL DEFAULT 0,             -- la versión del tope: el rev de antes de cambiarlo, que rev cambia también con cada gasto
    refreshed_on date                                   -- el último día que pidió otras puertas
);

-- offered es la de la puerta que se prepara sola: aún no la ha elegido nadie. path es cómo va su
-- camino.
CREATE TABLE burrows (
    id         bigserial PRIMARY KEY,
    uid        uuid NOT NULL DEFAULT uuidv7() UNIQUE,
    rev        bigint NOT NULL DEFAULT 0,
    owner      text NOT NULL REFERENCES people ON DELETE CASCADE,
    state      text NOT NULL CHECK (state IN ('offered', 'open', 'paused', 'done')),
    path       text NOT NULL CHECK (path IN ('none', 'queued', 'writing', 'ready', 'failed')),
    created_at timestamptz NOT NULL,
    touched_at timestamptz NOT NULL,  -- la última vez que se leyó algo: la de hoy es la más reciente
    sealed     bytea NOT NULL         -- la puerta y el nombre del camino
);
CREATE INDEX burrows_owner ON burrows (owner, id);

CREATE TABLE doors (
    id         bigserial PRIMARY KEY,
    uid        uuid NOT NULL DEFAULT uuidv7() UNIQUE,
    rev        bigint NOT NULL DEFAULT 0,
    owner      text NOT NULL REFERENCES people ON DELETE CASCADE,
    state      text NOT NULL CHECK (state IN ('offered', 'chosen', 'gone')),
    burrow_id  bigint REFERENCES burrows ON DELETE SET NULL,
    created_at timestamptz NOT NULL,
    sealed     bytea NOT NULL         -- la pregunta y la semilla de la que sale
);
CREATE INDEX doors_owner ON doors (owner, id);
CREATE INDEX doors_burrow ON doors (burrow_id);

-- unlocked va aparte de state: el siguiente se escribe mientras se lee este, antes de que toque.
CREATE TABLE steps (
    id         bigserial PRIMARY KEY,
    uid        uuid NOT NULL DEFAULT uuidv7() UNIQUE,
    rev        bigint NOT NULL DEFAULT 0,
    owner      text NOT NULL REFERENCES people ON DELETE CASCADE,
    burrow_id  bigint NOT NULL REFERENCES burrows ON DELETE CASCADE,
    n          integer NOT NULL,
    state      text NOT NULL CHECK (state IN ('none', 'queued', 'writing', 'ready', 'failed', 'read')),
    unlocked   boolean NOT NULL,
    written_at timestamptz,
    opened_at  timestamptz,
    read_at    timestamptz,
    sealed     bytea NOT NULL,        -- el paso, qué le pareció y a dónde lleva su puente
    reading    bytea,                 -- la lectura
    UNIQUE (burrow_id, n)
);
CREATE INDEX steps_owner ON steps (owner, state);

CREATE TABLE reviews (
    id      bigserial PRIMARY KEY,
    uid     uuid NOT NULL DEFAULT uuidv7() UNIQUE,
    rev     bigint NOT NULL DEFAULT 0,
    owner   text NOT NULL REFERENCES people ON DELETE CASCADE,
    step_id bigint NOT NULL UNIQUE REFERENCES steps ON DELETE CASCADE,
    stage   smallint NOT NULL,        -- 1, 2 o 3: a los 3, 10 y 30 días
    due_on  date NOT NULL,
    done_at timestamptz,
    sealed  bytea NOT NULL            -- la pregunta y la respuesta
);
CREATE INDEX reviews_due ON reviews (owner, due_on) WHERE done_at IS NULL;

-- Lo que cuesta escribir, por meses y de cada persona.
CREATE TABLE spending (
    owner  text NOT NULL REFERENCES people ON DELETE CASCADE,
    month  date NOT NULL,
    micros bigint NOT NULL,           -- millonésimas de euro
    PRIMARY KEY (owner, month)
);

-- La cola. doors busca puertas, path traza un camino y write escribe un paso.
CREATE TABLE jobs (
    id         bigserial PRIMARY KEY,
    owner      text NOT NULL REFERENCES people ON DELETE CASCADE,
    kind       text NOT NULL CHECK (kind IN ('doors', 'path', 'write')),
    burrow_id  bigint REFERENCES burrows ON DELETE CASCADE,
    step_id    bigint REFERENCES steps ON DELETE CASCADE,
    state      text NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'running', 'failed')), -- failed también es el de una madriguera que se ha dejado
    attempts   integer NOT NULL DEFAULT 0,
    run        uuid,                  -- cuál de las veces lo está haciendo: la de antes ya no guarda nada
    run_at     timestamptz NOT NULL,  -- cuándo le toca, como pronto
    created_at timestamptz NOT NULL,  -- cuándo se pidió
    started_at timestamptz,           -- cuándo ha empezado; en la cola, no lo ha hecho
    asked      jsonb NOT NULL DEFAULT '{}' -- lo que se le ha pedido al modelo y no ha contestado: solo cuándo y cuánto puede costar
);
CREATE UNIQUE INDEX jobs_doors ON jobs (owner) WHERE kind = 'doors';
CREATE UNIQUE INDEX jobs_path ON jobs (burrow_id) WHERE kind = 'path';
CREATE UNIQUE INDEX jobs_write ON jobs (step_id) WHERE kind = 'write';

-- Las fases que ya se han hecho de un trabajo, para no pagarlas otra vez si se corta.
CREATE TABLE drafts (
    job_id bigint NOT NULL REFERENCES jobs ON DELETE CASCADE,
    phase  text NOT NULL,
    micros bigint NOT NULL,           -- lo que ha costado
    sealed bytea NOT NULL,
    PRIMARY KEY (job_id, phase)
);

-- Lo de las operaciones (platform/ops), igual en todas las apps: qué ha cambiado desde la
-- última vez (changes), peticiones que se pueden repetir (idempotency) y lo que falta por
-- confirmar (confirmations).
--
-- En claro, solo ids, dueños, horas, qué clase de cosa es y qué operación. Conservación: una
-- línea de changes, mientras viva su fila y 90 días después de borrada; idempotency, 30 días;
-- confirmations, un día. Todo se va con su dueño.

CREATE SEQUENCE change_seq;

-- Una línea por fila viva y una por fila borrada: no es un historial. Un cliente pide lo que
-- tenga un seq mayor que el último que vio.
CREATE TABLE changes (
    owner     text NOT NULL REFERENCES people ON DELETE CASCADE,
    entity_id uuid NOT NULL,                  -- el uid de la fila
    entity    text NOT NULL,                  -- burrow, door, review, settings o step
    seq       bigint NOT NULL,                -- el rev de la fila
    deleted   boolean NOT NULL,
    at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (owner, entity_id)
);
CREATE INDEX changes_seq ON changes (owner, seq);

-- El mayor seq de las líneas de filas borradas que ya se han tirado: quien se quedó antes
-- tiene que empezar de cero.
CREATE TABLE sync_floor (
    owner text PRIMARY KEY REFERENCES people ON DELETE CASCADE,
    seq   bigint NOT NULL
);

-- Lo que se contestó a cada clave, para contestar lo mismo si la petición se repite.
CREATE TABLE idempotency (
    owner      text NOT NULL REFERENCES people ON DELETE CASCADE,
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
    owner      text NOT NULL REFERENCES people ON DELETE CASCADE,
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
-- confirmado. Al borrar a una persona, la cascada no apunta nada: ya no está en people.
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
        SELECT p.owner, r.uid, TG_ARGV[0], r.rev, TG_OP = 'DELETE' FROM people p WHERE p.owner = r.owner
        ON CONFLICT (owner, entity_id) DO UPDATE SET seq = excluded.seq, deleted = excluded.deleted, at = now();
    RETURN NULL;
END $$;

CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON people FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON people FOR EACH ROW EXECUTE FUNCTION note_change('settings');
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON burrows FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON burrows FOR EACH ROW EXECUTE FUNCTION note_change('burrow');
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON doors FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON doors FOR EACH ROW EXECUTE FUNCTION note_change('door');
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON steps FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON steps FOR EACH ROW EXECUTE FUNCTION note_change('step');
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON reviews FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON reviews FOR EACH ROW EXECUTE FUNCTION note_change('review');
