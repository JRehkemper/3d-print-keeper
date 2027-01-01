-- 0006 search: the expression GIN index behind the search page's
-- full-text query (issue 011; ADR 0004).
--
-- Version 0005 is deliberately unused — the gcode_profile migration
-- (issue 013, open PR #53) claims it. Two migrations sharing a version
-- number abort golang-migrate; gaps do not (docs/GUIDELINES.md).
--
-- The index expression must match the query's to_tsvector call exactly
-- — same text search configuration ('english') and the same coalesce —
-- or the planner will not use it. The coalesce is load-bearing: a NULL
-- description would otherwise make the whole concatenation NULL and the
-- model's name unsearchable.
--
-- Measured at personal scale the planner may still choose a sequential
-- scan (the search also walks version labels/notes and tag names, which
-- have no index); the trigger-maintained tsvector column is the
-- documented upgrade path if that ever matters (ADR 0004) — not built
-- here.

CREATE INDEX model_search_idx ON model
	USING GIN (to_tsvector('english', name || ' ' || coalesce(description, '')));
