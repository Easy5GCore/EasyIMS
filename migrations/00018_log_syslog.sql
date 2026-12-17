-- +goose Up
-- Log shipping moves from SFTP to syslog (ADR-0041). A destination is now a
-- syslog receiver (UDP, TCP or TLS) with a message style, facility and
-- filters. Existing SFTP destinations are kept by name and filters, but
-- disabled and flagged needs_reconfig: their server, port and transport
-- must be chosen again. Their SSH key pairs are deleted from the secret
-- store; TLS material of the new destinations is in secrets named
-- logship.<id>.tls_ca, logship.<id>.tls_cert and logship.<id>.tls_key.

ALTER TABLE log_destinations
    ADD COLUMN transport       VARCHAR(8)   NOT NULL DEFAULT 'tcp' AFTER port,
    ADD COLUMN facility        TINYINT      NOT NULL DEFAULT 16,
    ADD COLUMN app_name        VARCHAR(48)  NOT NULL DEFAULT '',
    ADD COLUMN hostname        VARCHAR(255) NOT NULL DEFAULT '',
    ADD COLUMN units           TEXT         NULL,
    ADD COLUMN tls_server_name VARCHAR(253) NOT NULL DEFAULT '',
    ADD COLUMN tls_verify      BOOLEAN      NOT NULL DEFAULT TRUE,
    ADD COLUMN has_ca          BOOLEAN      NOT NULL DEFAULT FALSE,
    ADD COLUMN has_client_cert BOOLEAN      NOT NULL DEFAULT FALSE,
    ADD COLUMN max_backlog     INT UNSIGNED NOT NULL DEFAULT 200000,
    ADD COLUMN needs_reconfig  BOOLEAN      NOT NULL DEFAULT FALSE,
    ADD COLUMN dropped_lines   BIGINT UNSIGNED NOT NULL DEFAULT 0;

UPDATE log_destinations SET
    needs_reconfig = TRUE,
    enabled = FALSE,
    port = 514,
    transport = 'tcp',
    units = '[]',
    format = CASE format WHEN 'jsonl' THEN 'json' ELSE 'rfc5424' END,
    last_error = NULL,
    last_error_at = NULL;

DELETE FROM secrets WHERE name LIKE 'logship.%.ssh_key';

ALTER TABLE log_destinations
    MODIFY COLUMN format VARCHAR(16) NOT NULL DEFAULT 'rfc5424',
    DROP COLUMN username,
    DROP COLUMN remote_dir,
    DROP COLUMN interval_seconds,
    DROP COLUMN gzip,
    DROP COLUMN public_key,
    DROP COLUMN public_key_fp,
    DROP COLUMN host_key,
    DROP COLUMN host_key_fp,
    DROP COLUMN host_key_accepted_at,
    DROP COLUMN last_file,
    DROP COLUMN last_lines,
    DROP COLUMN shipped_files;

-- +goose Down
-- The SFTP columns come back empty; syslog destinations stay as rows that
-- the old code can't ship (no keys).
ALTER TABLE log_destinations
    ADD COLUMN username VARCHAR(64) NOT NULL DEFAULT '',
    ADD COLUMN remote_dir VARCHAR(512) NOT NULL DEFAULT '',
    ADD COLUMN interval_seconds INT UNSIGNED NOT NULL DEFAULT 300,
    ADD COLUMN gzip BOOLEAN NOT NULL DEFAULT TRUE,
    ADD COLUMN public_key VARCHAR(1024) NOT NULL DEFAULT '',
    ADD COLUMN public_key_fp VARCHAR(128) NOT NULL DEFAULT '',
    ADD COLUMN host_key VARCHAR(8192) NOT NULL DEFAULT '',
    ADD COLUMN host_key_fp VARCHAR(128) NOT NULL DEFAULT '',
    ADD COLUMN host_key_accepted_at DATETIME(6) NULL,
    ADD COLUMN last_file VARCHAR(512) NOT NULL DEFAULT '',
    ADD COLUMN last_lines INT UNSIGNED NOT NULL DEFAULT 0,
    ADD COLUMN shipped_files BIGINT UNSIGNED NOT NULL DEFAULT 0;
UPDATE log_destinations SET enabled = FALSE,
    format = CASE format WHEN 'json' THEN 'jsonl' ELSE 'syslog' END;
ALTER TABLE log_destinations
    MODIFY COLUMN format VARCHAR(16) NOT NULL DEFAULT 'jsonl',
    DROP COLUMN transport, DROP COLUMN facility, DROP COLUMN app_name, DROP COLUMN hostname,
    DROP COLUMN units, DROP COLUMN tls_server_name, DROP COLUMN tls_verify, DROP COLUMN has_ca,
    DROP COLUMN has_client_cert, DROP COLUMN max_backlog, DROP COLUMN needs_reconfig,
    DROP COLUMN dropped_lines;
