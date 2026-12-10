-- +goose Up
-- SIP trace: messages mirrored by Kamailio siptrace (HEP) and decoded from
-- agent packet captures, grouped into dialogs (SIP Call-ID, or Diameter
-- Session-Id for Diameter sessions). Payloads are stored with keys and
-- authentication vectors already removed. Bounded by trace.settings
-- (message count and age), pruned by easyims-api every minute.

CREATE TABLE trace_dialogs (
    id           BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    dkey         VARCHAR(255)    CHARACTER SET ascii COLLATE ascii_bin NOT NULL,
    kind         VARCHAR(16)     NOT NULL, -- call|registration|message|subscription|other|diameter
    method       VARCHAR(32)     NOT NULL,
    first_ts     DATETIME(6)     NOT NULL,
    last_ts      DATETIME(6)     NOT NULL,
    from_uri     VARCHAR(255)    NOT NULL DEFAULT '',
    to_uri       VARCHAR(255)    NOT NULL DEFAULT '',
    src_addr     VARCHAR(64)     NOT NULL DEFAULT '',
    dst_addr     VARCHAR(64)     NOT NULL DEFAULT '',
    state        VARCHAR(16)     NOT NULL DEFAULT '',
    final_status INT             NOT NULL DEFAULT 0,
    final_reason VARCHAR(255)    NOT NULL DEFAULT '',
    msg_count    INT             NOT NULL DEFAULT 0,
    failed       BOOLEAN         NOT NULL DEFAULT FALSE,
    search       TEXT            NOT NULL,
    UNIQUE KEY ux_trace_dialogs_dkey (dkey),
    KEY ix_trace_dialogs_last (last_ts),
    KEY ix_trace_dialogs_first (first_ts)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

CREATE TABLE trace_messages (
    id          BIGINT UNSIGNED NOT NULL AUTO_INCREMENT PRIMARY KEY,
    dialog_id   BIGINT UNSIGNED NOT NULL,
    ts          DATETIME(6)     NOT NULL,
    source      VARCHAR(16)     NOT NULL, -- siptrace|capture
    node        VARCHAR(16)     NOT NULL DEFAULT '', -- reporting CSCF (siptrace)
    proto       VARCHAR(16)     NOT NULL, -- sip|diameter
    transport   VARCHAR(8)      NOT NULL,
    src_ip      VARCHAR(45)     NOT NULL,
    src_port    INT             NOT NULL,
    dst_ip      VARCHAR(45)     NOT NULL,
    dst_port    INT             NOT NULL,
    call_id     VARCHAR(255)    CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
    session_id  VARCHAR(255)    CHARACTER SET ascii COLLATE ascii_bin NOT NULL DEFAULT '',
    method      VARCHAR(32)     NOT NULL DEFAULT '',
    status      INT             NOT NULL DEFAULT 0,
    is_request  BOOLEAN         NOT NULL,
    cseq        INT             NOT NULL DEFAULT 0,
    summary     VARCHAR(255)    NOT NULL DEFAULT '',
    identities  VARCHAR(1024)   NOT NULL DEFAULT '',
    ue_ip       VARCHAR(45)     NOT NULL DEFAULT '',
    payload     MEDIUMBLOB      NOT NULL,
    KEY ix_trace_messages_dialog (dialog_id, ts),
    KEY ix_trace_messages_ts (ts),
    KEY ix_trace_messages_session (session_id),
    KEY ix_trace_messages_proto_ts (proto, ts)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

-- +goose Down
DROP TABLE trace_messages;
DROP TABLE trace_dialogs;
