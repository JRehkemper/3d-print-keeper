-- 0009 image format (issue 70): photos of the printed object and
-- reference shots go through the same ingest path as every other file —
-- same blob store, same dedup, same download endpoint — so images
-- become a first-class format with a seeded row, not the
-- unknown-format fallback. The format package maps the image extensions
-- (png, jpg, jpeg, gif, webp) to this name.
--
-- Additive and reversible: migrate down drops the row again. A file
-- that references 'image' holds the line — the foreign key refuses the
-- delete until those files are gone, which is the honest answer.

INSERT INTO file_format (name, description) VALUES
	('image', 'Image — photos and reference shots (png, jpg, jpeg, gif, webp)');