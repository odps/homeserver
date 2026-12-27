-- clase: expand
-- Turnos, hilo, memoria y chat web (4a). Solo añade: la versión anterior escribe en
-- messages, chats y usage sin saber de estas columnas, y no mira las tablas nuevas.
-- Lo que dice alguien va en «sealed» (platform/seal); en claro, fechas, estados,
-- nombres de herramientas e identificadores.
ALTER TABLE chats
    ADD COLUMN owner       text,                       -- cuenta de las apps a la que está unida
    ADD COLUMN owner_since timestamptz,                -- antes de esto era de otra: en la web no sale
    ADD COLUMN last_seq    bigint NOT NULL DEFAULT 0;  -- último events.seq

-- Un mensaje de la persona y lo que se hace con él.
CREATE TABLE turns (
    id                bigserial PRIMARY KEY,
    chat_id           bigint NOT NULL,
    owner             text NOT NULL DEFAULT '',
    client_id         text CHECK (length(client_id) BETWEEN 1 AND 64), -- web: el id_cliente; Telegram: tg:<message_id>
    via               text NOT NULL CHECK (via IN ('telegram', 'web')),
    state             text NOT NULL DEFAULT 'espera'
                      CHECK (state IN ('espera', 'en_curso', 'hecho', 'fallido', 'parado', 'interrumpido')),
    error_code        text,
    can_retry         boolean NOT NULL DEFAULT true,   -- false: llevaba una foto o un PDF, que no se guardan
    attempts          int NOT NULL DEFAULT 0,
    said_at           timestamptz NOT NULL,
    created_at        timestamptz NOT NULL DEFAULT now(),
    finished_at       timestamptz,
    effort            text,
    rounds            int NOT NULL DEFAULT 0,
    prompt_tokens     bigint NOT NULL DEFAULT 0,
    cached_tokens     bigint NOT NULL DEFAULT 0,
    completion_tokens bigint NOT NULL DEFAULT 0,       -- con las de razonar
    reasoning_tokens  bigint NOT NULL DEFAULT 0,
    cost_micros       bigint NOT NULL DEFAULT 0        -- millonésimas de euro
);
CREATE UNIQUE INDEX turns_client ON turns (chat_id, client_id) WHERE client_id IS NOT NULL;
CREATE INDEX turns_open ON turns (chat_id, id) WHERE state IN ('espera', 'en_curso');

ALTER TABLE messages
    ADD COLUMN turn_id bigint,                         -- sin él: lo escribió la versión anterior
    ADD COLUMN said_at timestamptz,                    -- sin él vale created_at
    ADD COLUMN outside boolean NOT NULL DEFAULT false; -- contestado habiendo leído algo de fuera

-- Lo que han devuelto las herramientas (7 días). Sirve para «el segundo» o «ese» y para no
-- repetir al reintentar lo que ya se hizo.
CREATE TABLE tool_results (
    id         bigserial PRIMARY KEY,
    chat_id    bigint NOT NULL,
    turn_id    bigint NOT NULL,
    tool       text NOT NULL,
    writes     boolean NOT NULL,
    state      text NOT NULL CHECK (state IN ('empezada', 'hecha', 'error', 'falta_boton')),
    call_key   bigint NOT NULL,                        -- huella de nombre y argumentos
    outside    boolean NOT NULL DEFAULT true,
    sealed     bytea NOT NULL,                         -- {"args":…,"resultado":…}, con etiquetas
    created_at timestamptz NOT NULL DEFAULT now()
);
CREATE INDEX tool_results_chat ON tool_results (chat_id, id DESC);
CREATE INDEX tool_results_turn ON tool_results (turn_id);

-- Resumen de lo que ya no cabe en el hilo. Uno por conversación.
CREATE TABLE summaries (
    chat_id    bigint PRIMARY KEY,
    upto_id    bigint NOT NULL,                        -- último messages.id que cubre
    sealed     bytea NOT NULL,
    last_at    timestamptz NOT NULL,                   -- fecha de lo último que cubre: a los 30 días se borra
    updated_at timestamptz NOT NULL DEFAULT now()
);

-- Lo que recuerda de la persona, por cuenta. Dura hasta que lo borra.
CREATE TABLE memories (
    id         uuid PRIMARY KEY,
    owner      text NOT NULL,
    state      text NOT NULL DEFAULT 'guardado' CHECK (state IN ('guardado', 'pendiente')),
    category   text NOT NULL CHECK (category IN ('persona', 'gusto', 'trato', 'costumbre', 'otro')),
    sealed     bytea NOT NULL,                         -- {"texto":…,"delicado":…,"sustituye":…}
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    expires_at timestamptz,                            -- solo las pendientes de su botón
    CHECK ((state = 'pendiente') = (expires_at IS NOT NULL))
);
CREATE INDEX memories_owner ON memories (owner, state);

-- Confirmaciones enseñadas, para que se resuelvan una vez y se vea en los dos sitios. Quien
-- sabe si el código vale sigue siendo la app.
CREATE TABLE asks (
    id          uuid PRIMARY KEY,                      -- lo que conoce la página; el código, no
    chat_id     bigint NOT NULL,
    owner       text NOT NULL,
    turn_id     bigint,
    code_key    bigint NOT NULL,                       -- huella de app y código
    sealed      bytea NOT NULL,                        -- app, código, título, texto, por qué
    state       text NOT NULL DEFAULT 'pendiente' CHECK (state IN ('pendiente', 'hecha', 'no', 'caducada')),
    tg_message  bigint,                                -- el mensaje de Telegram que lleva los botones
    expires_at  timestamptz NOT NULL,
    created_at  timestamptz NOT NULL DEFAULT now(),
    resolved_at timestamptz,
    UNIQUE (chat_id, code_key)
);

-- Lo que ve la página, en orden (48 horas).
CREATE TABLE events (
    chat_id    bigint NOT NULL,
    seq        bigint NOT NULL,
    owner      text NOT NULL,
    kind       text NOT NULL,
    turn_id    bigint,
    sealed     bytea NOT NULL,                         -- los datos, con etiquetas
    created_at timestamptz NOT NULL DEFAULT now(),
    PRIMARY KEY (chat_id, seq)
);
CREATE INDEX events_age ON events (created_at);

ALTER TABLE usage
    ADD COLUMN cached_tokens    bigint NOT NULL DEFAULT 0,
    ADD COLUMN reasoning_tokens bigint NOT NULL DEFAULT 0,
    ADD COLUMN cost_micros      bigint NOT NULL DEFAULT 0;
