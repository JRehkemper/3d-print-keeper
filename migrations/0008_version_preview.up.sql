-- 0008 version preview (issue 68): a model version can carry a rendered
-- preview image — its STL mesh rendered to PNG at import time. The
-- preview is a property of the version, not an archived file: the file
-- list and counts stay honest, and the preview goes through the blob
-- store like any other blob, so identical STLs share one preview
-- (content-addressed dedup, ADR 0002). NULL means "no preview" —
-- versions without STLs, or STLs whose render failed (the render is
-- best-effort: the archived file is the source of truth).

ALTER TABLE model_version ADD COLUMN preview_sha256 char(64) REFERENCES blob(sha256);
