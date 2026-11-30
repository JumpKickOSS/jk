ALTER TABLE orders RENAME COLUMN status TO state;
ALTER TABLE orders ADD COLUMN shipped_at timestamptz, DROP COLUMN note;
ALTER TYPE order_status ADD VALUE 'cancelled' AFTER 'paid';
CREATE UNIQUE INDEX CONCURRENTLY customers_email_lower ON customers (lower(email)) WHERE email <> '';
