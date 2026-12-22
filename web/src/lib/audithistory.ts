// Shared types of the audit-log History button (components/history/AuditHistory):
// a page whose settings have no versioned store shows its actions from the audit log.

/** A History filter: its label and the audit actions (prefixes) it covers. */
export interface AuditGroup {
  key: string;
  label: string;
  actions: string[];
}

/** The audit record fields the history reads. */
export interface AuditEntry {
  action: string;
  target_id?: string;
  details?: unknown;
}
