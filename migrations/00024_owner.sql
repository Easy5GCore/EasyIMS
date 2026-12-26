-- +goose Up
-- Ownership by EasyManager (internal/owner, docs/guides/easymanager-ownership.md).
--
-- owner_code: the node's open owner code (one row, id 1). secret is the
-- code's one-time secret sealed with the key-encryption key (never shown
-- again after the code was made); state is the protocol's view (failures,
-- the server nonces handed out, the nonces seen, the last manager that
-- proved the code), JSON.
--
-- owner: the EasyManager that owns this appliance (one row, id 1): its
-- instance ID, name, web URL, its nodes (JSON: API URL and certificate pin
-- each), the addresses it calls from (JSON CIDRs, the owner token's allowed
-- sources), and the service account whose token it holds. Both tables live
-- in the management database, so an EasyIMS HA pair (whose database is
-- replicated) shares them.
CREATE TABLE owner_code (
  id          TINYINT UNSIGNED NOT NULL PRIMARY KEY,
  code_id     VARCHAR(32)   NOT NULL,
  secret      VARBINARY(256) NOT NULL,
  address     VARCHAR(64)   NOT NULL,
  fingerprint VARCHAR(128)  NOT NULL,
  created_at  DATETIME(6)   NOT NULL,
  expires_at  DATETIME(6)   NOT NULL,
  created_by  VARCHAR(128)  NOT NULL DEFAULT '',
  state       LONGTEXT      NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- A service account is a user nobody signs in as (no password sign-in); it
-- only holds API tokens. A token can be limited to source addresses.
ALTER TABLE users ADD COLUMN service BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE api_tokens ADD COLUMN allowed_sources TEXT NULL;

-- A session opened by the owner's single sign-on ticket: it belongs to the
-- owner's service account, acts with the named role and shows the person.
ALTER TABLE sessions ADD COLUMN via_owner BOOLEAN NOT NULL DEFAULT FALSE;
ALTER TABLE sessions ADD COLUMN owner_user VARCHAR(128) NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN owner_display VARCHAR(128) NOT NULL DEFAULT '';
ALTER TABLE sessions ADD COLUMN owner_role VARCHAR(64) NOT NULL DEFAULT '';

CREATE TABLE owner (
  id               TINYINT UNSIGNED NOT NULL PRIMARY KEY,
  instance_id      VARCHAR(64)   NOT NULL,
  name             VARCHAR(128)  NOT NULL,
  product          VARCHAR(64)   NOT NULL DEFAULT '',
  version          VARCHAR(64)   NOT NULL DEFAULT '',
  url              VARCHAR(255)  NOT NULL DEFAULT '',
  nodes            TEXT          NOT NULL,
  caller_addresses TEXT          NOT NULL,
  account_id       BIGINT UNSIGNED NOT NULL,
  token_prefix     VARCHAR(16)   NOT NULL,
  claimed_at       DATETIME(6)   NOT NULL,
  claimed_from     VARCHAR(64)   NOT NULL DEFAULT '',
  updated_at       DATETIME(6)   NOT NULL,
  CONSTRAINT fk_owner_account FOREIGN KEY (account_id) REFERENCES users(id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- Each node of the pair writes its own row at startup and whenever its
-- certificate changes (letter, host name, API URL, SHA-256 of its API leaf
-- certificate); the table is replicated, so either node answers
-- GET /owner/nodes for both and EasyManager can pin the other node.
CREATE TABLE owner_nodes (
  letter      CHAR(1)       NOT NULL PRIMARY KEY,
  name        VARCHAR(128)  NOT NULL,
  url         VARCHAR(255)  NOT NULL,
  fingerprint VARCHAR(128)  NOT NULL,
  updated_at  DATETIME(6)   NOT NULL
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- One-time single sign-on tickets (60 seconds, single use); only the hash
-- of the ticket is stored.
CREATE TABLE owner_sso_tickets (
  ticket_hash  BINARY(32)    NOT NULL PRIMARY KEY,
  username     VARCHAR(128)  NOT NULL,
  display_name VARCHAR(128)  NOT NULL DEFAULT '',
  role         VARCHAR(64)   NOT NULL,
  return_to    VARCHAR(512)  NOT NULL DEFAULT '/',
  expires_at   DATETIME(6)   NOT NULL,
  KEY ix_owner_sso_expires (expires_at)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE owner_nodes;
DROP TABLE owner_sso_tickets;
DROP TABLE owner;
ALTER TABLE sessions DROP COLUMN owner_role;
ALTER TABLE sessions DROP COLUMN owner_display;
ALTER TABLE sessions DROP COLUMN owner_user;
ALTER TABLE sessions DROP COLUMN via_owner;
ALTER TABLE api_tokens DROP COLUMN allowed_sources;
ALTER TABLE users DROP COLUMN service;
DROP TABLE owner_code;
