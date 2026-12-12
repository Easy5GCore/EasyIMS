-- +goose Up
-- The Overview's own per-minute samples (active calls, IPsec UEs) for the
-- last hour, so the trends survive an API restart. Prometheus has no such
-- series; the API prunes rows older than the window as it writes.
CREATE TABLE overview_samples (
  series VARCHAR(16) NOT NULL,
  t      BIGINT      NOT NULL,
  v      DOUBLE      NOT NULL,
  PRIMARY KEY (series, t)
) ENGINE=InnoDB;

-- +goose Down
DROP TABLE overview_samples;
