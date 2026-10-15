-- UNIQUE(email) bersifat case-sensitive. Constraint ini memaksa email selalu lowercase,
-- sehingga UNIQUE efektif case-insensitive untuk SEMUA jalur insert (app, seed, SQL manual).
ALTER TABLE users ADD CONSTRAINT chk_users_email_lower CHECK (email = lower(email));
