-- +goose Up
-- Alerts: one row per delivery of an alert to a notification channel
-- (firing, repeat reminder, resolved, or a channel test). The channels,
-- rules and the evaluator's state live in app_settings (alerts.*); channel
-- secrets are in the secret store. No secret is ever written here.
CREATE TABLE alert_history (
  id           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
  at           DATETIME(3)   NOT NULL,
  state        VARCHAR(16)   NOT NULL,
  severity     VARCHAR(16)   NOT NULL,
  rule_id      VARCHAR(48)   NOT NULL DEFAULT '',
  cond_key     VARCHAR(255)  NOT NULL DEFAULT '',
  title        VARCHAR(255)  NOT NULL,
  detail       VARCHAR(2048) NOT NULL DEFAULT '',
  channel_id   VARCHAR(32)   NOT NULL DEFAULT '',
  channel_name VARCHAR(64)   NOT NULL DEFAULT '',
  channel_type VARCHAR(16)   NOT NULL DEFAULT '',
  ok           TINYINT(1)    NOT NULL,
  error        VARCHAR(1024) NOT NULL DEFAULT '',
  KEY alert_history_at (at),
  KEY alert_history_state (state, at)
);

-- +goose Down
DROP TABLE alert_history;
