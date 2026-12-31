-- 0005 gcode_profile: metadata extracted from G-code files (issue 013,
-- ADR 0005). One row per file whose format is gcode — file_id is the
-- primary key, the foreign key, and the uniqueness at once. Nullable
-- columns are whatever the slicer header did not expose; source records
-- provenance ('extracted' or 'manual') and the ingest upsert never
-- overwrites a manual row (its ON CONFLICT ... WHERE clause enforces
-- that in one statement). The UI (issue 014) writes 'manual' rows when
-- the user corrects a field.
--
-- Version 0004 is deliberately unused: the tags migration (issue 009,
-- PR #49) claims it, and two migrations sharing a version number abort
-- golang-migrate (ErrDuplicateMigration). Gaps are fine — golang-migrate
-- applies what exists, in order.

CREATE TABLE gcode_profile (
	file_id            bigint PRIMARY KEY REFERENCES file(id) ON DELETE CASCADE,
	slicer             text,
	slicer_version     text,
	printer            text,
	filament           text,
	nozzle_diameter_mm numeric,
	layer_height_mm    numeric,
	est_print_time     interval,
	filament_length_mm bigint,
	layer_count        int,
	source             text NOT NULL CHECK (source IN ('extracted', 'manual')),
	updated_at         timestamptz NOT NULL DEFAULT now()
);