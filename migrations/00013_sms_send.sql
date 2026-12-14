-- +goose Up
-- Sending SMS from EasyIMS (ADR-0039). A saved recipient list holds
-- numbers (one per line, normalised). A send is one job's worth of
-- messages with one text; sms_send_recipients is its per-recipient
-- progress, kept as long as the send is in the history. The text is
-- cleared some days after the send finished (setting sms.send, text_days).
-- Times are UTC.
CREATE TABLE sms_recipient_lists (
  id          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  name        VARCHAR(80)     NOT NULL,
  description VARCHAR(255)    NOT NULL DEFAULT '',
  numbers     MEDIUMTEXT      NOT NULL,
  size        INT UNSIGNED    NOT NULL DEFAULT 0,
  created_by  VARCHAR(64)     NOT NULL DEFAULT '',
  created_at  DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at  DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  UNIQUE KEY sms_recipient_lists_name (name)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE sms_sends (
  id            BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  job_id        BIGINT UNSIGNED NULL,
  state         VARCHAR(16)     NOT NULL,
  sender        VARCHAR(32)     NOT NULL,
  source        VARCHAR(8)      NOT NULL,
  list_name     VARCHAR(80)     NOT NULL DEFAULT '',
  recipients    INT UNSIGNED    NOT NULL DEFAULT 0,
  parts         INT UNSIGNED    NOT NULL DEFAULT 1,
  encoding      VARCHAR(8)      NOT NULL DEFAULT 'gsm7',
  chars         INT UNSIGNED    NOT NULL DEFAULT 0,
  flash         TINYINT(1)      NOT NULL DEFAULT 0,
  rate_per_min  INT UNSIGNED    NOT NULL DEFAULT 60,
  text          MEDIUMTEXT      NULL,
  error         VARCHAR(512)    NOT NULL DEFAULT '',
  created_by    VARCHAR(64)     NOT NULL DEFAULT '',
  via           VARCHAR(8)      NOT NULL DEFAULT 'session',
  created_at    DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  started_at    DATETIME(3)     NULL,
  finished_at   DATETIME(3)     NULL,
  KEY sms_sends_created (created_at, id)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE sms_send_recipients (
  send_id    BIGINT UNSIGNED NOT NULL,
  seq        INT UNSIGNED    NOT NULL,
  number     VARCHAR(32)     NOT NULL,
  state      VARCHAR(12)     NOT NULL DEFAULT 'pending',
  smpp_ids   VARCHAR(255)    NOT NULL DEFAULT '',
  smsc_ids   VARCHAR(512)    NOT NULL DEFAULT '',
  reason     VARCHAR(255)    NOT NULL DEFAULT '',
  updated_at DATETIME(3)     NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  PRIMARY KEY (send_id, seq),
  KEY sms_send_recipients_state (send_id, state),
  CONSTRAINT sms_send_recipients_send FOREIGN KEY (send_id) REFERENCES sms_sends (id) ON DELETE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE sms_send_recipients;
DROP TABLE sms_sends;
DROP TABLE sms_recipient_lists;
