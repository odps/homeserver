-- clase: expand
-- Para las operaciones (platform/ops): el id de un libro que vale fuera de la base (uid) y las
-- peticiones que se pueden repetir (idempotency). Las otras tres tablas son del motor, que las
-- limpia una vez al día; aquí se quedan vacías: un libro compartido lo ven varias personas, y
-- eso no se puede sincronizar por changes (docs/CONVENTIONS.md, «Lo que no es una operación»).
-- Por lo mismo no hay rev ni disparadores. La versión anterior no conoce nada de esto y sigue
-- igual: al libro que añade le pone el uid la base.
--
-- En claro, solo ids, dueños, horas y qué operación. Conservación: idempotency, 30 días.
ALTER TABLE books ADD COLUMN uid uuid NOT NULL DEFAULT uuidv7();
CREATE UNIQUE INDEX books_uid ON books (uid);

CREATE TABLE changes (
    owner     text NOT NULL,
    entity_id uuid NOT NULL,
    entity    text NOT NULL,
    seq       bigint NOT NULL,
    deleted   boolean NOT NULL,
    at        timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (owner, entity_id)
);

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
