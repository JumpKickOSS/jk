ALTER TABLE orders RENAME COLUMN status TO state;
DO $$ BEGIN RAISE NOTICE 'backfill'; END $$;
