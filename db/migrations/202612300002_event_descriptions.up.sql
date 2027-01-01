BEGIN;

-- What whoever adds an event by hand says about it.
ALTER TABLE irl_events ADD COLUMN description TEXT NOT NULL DEFAULT '';

-- A tournament run on Woogles can be broadcast by its directors without this.
UPDATE permissions
SET description = 'Can add broadcasts that read their feed from another site.'
WHERE code = 'can_create_broadcasts';

COMMIT;
