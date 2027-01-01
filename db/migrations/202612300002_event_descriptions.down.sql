BEGIN;

UPDATE permissions
SET description = 'Can create and configure broadcast events.'
WHERE code = 'can_create_broadcasts';

ALTER TABLE irl_events DROP COLUMN description;

COMMIT;
