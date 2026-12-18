-- +goose Up
-- Subscribers imported from the linked EasyOpen5GS core: what the core's
-- subscriber digest was when EasyIMS last wrote the subscriber, so a later
-- preview can say "changed on the core since the import". Holds no keys: the
-- digest is the core's per-link HMAC and cannot be reversed to a key.
CREATE TABLE core_subscriber_sync (
  imsi        CHAR(15)     NOT NULL PRIMARY KEY,
  link_id     VARCHAR(64)  NOT NULL,
  digest      VARCHAR(80)  NOT NULL,
  action      VARCHAR(16)  NOT NULL,
  imported_at DATETIME(3)  NOT NULL DEFAULT CURRENT_TIMESTAMP(3)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;

-- +goose Down
DROP TABLE core_subscriber_sync;
