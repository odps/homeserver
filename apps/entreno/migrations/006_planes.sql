-- clase: expand
-- Planes de entrenamiento y molestias. Como el resto: cifrado (platform/seal), en claro solo el
-- dueño, las fechas, los identificadores y si el plan es el que se sigue. Se conservan mientras
-- se use la app; cada cosa se puede borrar desde la web.

-- Un plan: nombre, comienzo, semanas, orden y fases. Sus sesiones son rutinas (routines), que
-- llevan dentro de lo cifrado el uid del plan. Como mucho uno en marcha por persona.
CREATE TABLE plans (
    uid        uuid PRIMARY KEY DEFAULT uuidv7(),
    owner      text NOT NULL,
    active     boolean NOT NULL DEFAULT true,
    sealed     bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    updated_at timestamptz NOT NULL DEFAULT now(),
    rev        bigint NOT NULL DEFAULT 0
);
CREATE UNIQUE INDEX plans_active ON plans (owner) WHERE active;
CREATE INDEX plans_owner ON plans (owner, created_at DESC);
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON plans FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON plans FOR EACH ROW EXECUTE FUNCTION note_change('plan');

-- Molestias: qué zona, cuánto (0 a 10) y una nota.
CREATE TABLE pains (
    uid        uuid PRIMARY KEY DEFAULT uuidv7(),
    owner      text NOT NULL,
    day        date NOT NULL,
    sealed     bytea NOT NULL,
    created_at timestamptz NOT NULL DEFAULT now(),
    rev        bigint NOT NULL DEFAULT 0
);
CREATE INDEX pains_owner_day ON pains (owner, day DESC);
CREATE TRIGGER change_rev BEFORE INSERT OR UPDATE ON pains FOR EACH ROW EXECUTE FUNCTION note_change();
CREATE TRIGGER change_log AFTER INSERT OR UPDATE OR DELETE ON pains FOR EACH ROW EXECUTE FUNCTION note_change('pain');
