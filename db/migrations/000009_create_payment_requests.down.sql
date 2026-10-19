DROP INDEX IF EXISTS uq_transactions_payment_request_type;
ALTER TABLE transactions DROP CONSTRAINT IF EXISTS chk_transactions_payment_request;
ALTER TABLE transactions DROP CONSTRAINT IF EXISTS fk_transactions_payment_request;
DROP TABLE IF EXISTS payment_requests;
