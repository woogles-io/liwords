-- The column comes back empty: what it held is gone.
ALTER TABLE games ADD COLUMN quickdata jsonb;
