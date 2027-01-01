-- 0009 image format: revert (issue 70).
--
-- Deletes the seeded row; a file that still references 'image' makes
-- the foreign key refuse, until those files are gone.
DELETE FROM file_format WHERE name = 'image';