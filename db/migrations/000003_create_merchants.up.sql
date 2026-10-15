CREATE TABLE merchants (
    id            UUID PRIMARY KEY DEFAULT uuidv7(),
    user_id       UUID NOT NULL UNIQUE REFERENCES users(id),
    business_name TEXT NOT NULL,
    api_key_hash  TEXT NOT NULL UNIQUE,
    callback_url  TEXT NOT NULL,
    balance       NUMERIC(19,2) NOT NULL DEFAULT 0 CHECK (balance >= 0),
    created_at    TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT now()
);
