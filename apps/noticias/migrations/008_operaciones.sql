-- clase: expand
-- Para las operaciones (platform/ops): peticiones que se pueden repetir (idempotency). Las
-- otras tres tablas son del motor, que las limpia una vez al día; aquí se quedan vacías,
-- porque esta app ni sincroniza filas ni ofrece operaciones al asistente. La versión
-- anterior no las conoce y sigue igual.
--
-- En claro, solo ids, dueños, horas y qué operación. Conservación: idempotency, 30 días.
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
