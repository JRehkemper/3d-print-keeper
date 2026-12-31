-- 0002 core schema: blob, file_format (seeded), model, model_version,
-- file (issue 003; data model per ADR 0002 and ARCHITECTURE §4).
--
-- Columns §4 leaves unspecified are NOT NULL where the ingest contract
-- always has them (identity ids, FKs, names, sizes, timestamps); they
-- are nullable exactly where §4 says so.

CREATE TABLE blob (
	sha256     char(64) PRIMARY KEY,
	size       bigint NOT NULL CHECK (size > 0),
	created_at timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE file_format (
	name        text PRIMARY KEY,
	description text
);

-- The formats the ingest maps file extensions to (issue 005); unknown
-- extensions map to 'unknown' and the file is still stored.
INSERT INTO file_format (name, description) VALUES
	('stl',     'STL — stereolithography mesh'),
	('gcode',   'G-code — sliced printer instructions'),
	('3mf',     '3MF — 3D Manufacturing Format'),
	('step',    'STEP — ISO 10303 CAD (.step)'),
	('stp',     'STEP — ISO 10303 CAD (.stp)'),
	('obj',     'OBJ — Wavefront .obj mesh'),
	('amf',     'AMF — Additive Manufacturing Format'),
	('ply',     'PLY — polygon file format'),
	('off',     'OFF — object file format mesh'),
	('unknown', 'Unrecognized extension — the file is still stored');

CREATE TABLE model (
	id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	name        text NOT NULL,
	description text,
	source_url  text, -- Thingiverse/Printables/other link (issue 017)
	source_site text, -- detected: thingiverse, printables, other
	source_note text,
	created_at  timestamptz NOT NULL DEFAULT now(),
	updated_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE model_version (
	id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	model_id   bigint NOT NULL REFERENCES model(id),
	version_no int  NOT NULL,
	label      text, -- e.g. "v2 — fixed overhang"
	notes      text,
	created_at timestamptz NOT NULL DEFAULT now(),
	UNIQUE (model_id, version_no)
);

CREATE TABLE file (
	id            bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	version_id    bigint NOT NULL REFERENCES model_version(id),
	blob_sha256   char(64) NOT NULL REFERENCES blob(sha256),
	original_name text NOT NULL, -- filename as uploaded
	format        text NOT NULL REFERENCES file_format(name),
	size          bigint NOT NULL,
	created_at    timestamptz NOT NULL DEFAULT now()
);

-- Postgres does not index FK columns automatically (unlike MySQL):
-- version lookups ("which files does this version have?", issue 007)
-- need this index. model_version needs no extra index — the UNIQUE
-- constraint already indexes (model_id, version_no), and btree scans
-- run backwards, so "latest version of a model" is covered without a
-- separate DESC index.
CREATE INDEX file_version_id_idx ON file (version_id);
