-- 0002 core schema: revert (issue 003). Drop in reverse dependency
-- order; each table's indexes go with it.
DROP TABLE file;
DROP TABLE model_version;
DROP TABLE model;
DROP TABLE file_format;
DROP TABLE blob;
