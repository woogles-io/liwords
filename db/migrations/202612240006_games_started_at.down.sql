SET lock_timeout = '5s';
ALTER TABLE games DROP COLUMN IF EXISTS started_at;
RESET lock_timeout;
