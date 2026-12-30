-- 0001 baseline: a harmless placeholder that exercises the migration
-- tooling end-to-end (issue 002). The real schema lands with issue 003.
CREATE TABLE IF NOT EXISTS _migrations_meta (
	note text NOT NULL DEFAULT 'baseline'
);