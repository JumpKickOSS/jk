SET search_path = billing, public;
CREATE SCHEMA billing;
CREATE TABLE invoices (
    id       uuid PRIMARY KEY,
    order_id bigint REFERENCES public.orders (id),
    "PDF"    bytea
);
DO $$ BEGIN RAISE NOTICE 'backfill'; END $$;
GRANT SELECT ON invoices TO reporting;
