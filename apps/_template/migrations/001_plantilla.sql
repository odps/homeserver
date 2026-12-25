-- Apuntes. Cada persona ve solo los suyos. Lo que escribe va cifrado (platform/seal); en
-- claro solo el dueño, el id y cuándo se creó.
--
-- Conservación: hasta que la persona los borra.
CREATE TABLE items (
    id         bigserial PRIMARY KEY,
    owner      text NOT NULL,
    created_at timestamptz NOT NULL,
    sealed     bytea NOT NULL        -- título y nota
);
CREATE INDEX items_owner ON items (owner, id);
