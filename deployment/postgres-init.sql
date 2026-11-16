-- Runs only when the official PostgreSQL image initializes an empty volume.
\getenv app_password LUNARVOW_DB_PASSWORD
CREATE ROLE lunarvow LOGIN NOSUPERUSER NOCREATEDB NOCREATEROLE PASSWORD :'app_password';
ALTER DATABASE lunarvow OWNER TO lunarvow;
REVOKE ALL ON DATABASE lunarvow FROM PUBLIC;
\unset app_password
