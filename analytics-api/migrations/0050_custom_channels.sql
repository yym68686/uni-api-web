CREATE TABLE console_custom_channels (
    owner TEXT NOT NULL,
    id TEXT PRIMARY KEY,
    name TEXT NOT NULL,
    models JSONB NOT NULL,
    encrypted_definition TEXT NOT NULL,
    checks JSONB NOT NULL DEFAULT '{}'::jsonb,
    created_at TIMESTAMPTZ NOT NULL DEFAULT now(),
    UNIQUE (owner, name)
);
