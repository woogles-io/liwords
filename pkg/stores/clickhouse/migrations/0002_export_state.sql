-- How far each export has got (pkg/statsexport): for stats_export, the
-- latest game_players.updated_at it has exported. Kept here, with the rows
-- it describes, so that restoring ClickHouse from a snapshot rolls it back
-- with them and the export fills the gap, rather than a Postgres copy
-- saying the missing rows are there.
CREATE TABLE IF NOT EXISTS export_state (
    name       String,
    watermark  DateTime64(6, 'UTC'),
    updated_at DateTime64(6, 'UTC')
) ENGINE = ReplacingMergeTree(updated_at)
ORDER BY name;
