-- Run as the database administrator, connected to lunarvow after loading pg_textsearch.
\set ON_ERROR_STOP on
CREATE EXTENSION IF NOT EXISTS vector;
CREATE EXTENSION IF NOT EXISTS pg_jieba;
CREATE EXTENSION IF NOT EXISTS pg_textsearch;
-- An existing v14 volume may already have been migrated with plain PostgreSQL.
SELECT 'SET ROLE lunarvow; SELECT public.install_memory_search(); RESET ROLE'
WHERE to_regprocedure('public.install_memory_search()') IS NOT NULL \gexec

SELECT 'SET ROLE lunarvow; SELECT public.install_artifact_search(); RESET ROLE'
WHERE to_regprocedure('public.install_artifact_search()') IS NOT NULL \gexec
