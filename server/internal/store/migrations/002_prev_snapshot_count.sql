-- Track each group's previous snapshot count across report upserts so the
-- rule engine can detect mass snapshot deletions.

ALTER TABLE "groups" ADD COLUMN prev_snapshot_count INTEGER;
