-- 0004 tags: tag and model_tag (issue 009; ADR 0003 — tags are global in
-- v1, no per-user scoping).
--
-- Tag names are stored lowercase: the query layer normalizes on write and
-- lookup (internal/db/tags.go), so the UNIQUE constraint enforces
-- case-insensitive uniqueness ("Bracket" and "bracket" are one tag) and
-- the search join (issue 011) can match names as stored.

CREATE TABLE tag (
	id          bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	name        text NOT NULL UNIQUE, -- lowercase; uniqueness is case-insensitive
	description text,
	created_at  timestamptz NOT NULL DEFAULT now()
);

CREATE TABLE model_tag (
	model_id bigint NOT NULL REFERENCES model(id),
	tag_id   bigint NOT NULL REFERENCES tag(id),
	PRIMARY KEY (model_id, tag_id)
);

-- Filtering the model list by tag and the usage counts walk model_tag by
-- tag_id; the composite PK's leading column is model_id, so this index
-- serves those queries.
CREATE INDEX model_tag_tag_idx ON model_tag (tag_id);
