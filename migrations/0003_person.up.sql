-- 0003 person: who requested it / who it's for (issue 010). Persons are
-- metadata records, not accounts (ADR 0003); the user_id column arrives
-- with multi-user (issue 019). The queue (roadmap 015-016) links print
-- requests to persons — that table lands with its own migration.

CREATE TABLE person (
	id         bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
	name       text NOT NULL UNIQUE, -- one person, one name; duplicates would be an ADR + migration (issue 010 notes)
	email      text,
	notes      text,
	created_at timestamptz NOT NULL DEFAULT now()
);
