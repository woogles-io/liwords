BEGIN;
DELETE FROM role_permissions
WHERE permission_id = (SELECT id FROM permissions WHERE code = 'can_manage_events');
DELETE FROM permissions WHERE code = 'can_manage_events';
ALTER TABLE collections DROP COLUMN event_id;
ALTER TABLE broadcasts DROP COLUMN event_id;
DROP TABLE irl_event_games;
DROP TABLE irl_event_sources;
DROP TABLE irl_events;
COMMIT;
