-- clase: expand
-- Lo que ha leído cada persona. Del enlace solo queda la huella (platform/seal): qué lee
-- alguien no se puede saber mirando la tabla. Se borra a los 60 días, como los digests.
CREATE TABLE reads (
    username    text NOT NULL,
    link_token  bigint NOT NULL,
    read_at     timestamptz NOT NULL,
    PRIMARY KEY (username, link_token)
);
