-- The columns come back empty: the stats are in ClickHouse.
ALTER TABLE profiles ADD COLUMN stats jsonb;
ALTER TABLE games ADD COLUMN stats jsonb;
