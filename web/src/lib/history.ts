// Labels and rules for the configuration history (component versions and
// file revisions) and the rollback dialog. Pure, so node --test can run it.

export type HistoryTone = 'neutral' | 'ok' | 'warn' | 'err' | 'info' | 'accent'

export interface SourceInfo {
  label: string
  tone: HistoryTone
}

const versionSources: Record<string, SourceInfo> = {
  gui: { label: 'GUI edit', tone: 'accent' },
  ims_deploy: { label: 'IMS deploy', tone: 'info' },
  pstn_deploy: { label: 'PSTN deploy', tone: 'info' },
  sms_deploy: { label: 'SMS deploy', tone: 'info' },
  mmtel_deploy: { label: 'MMTel deploy', tone: 'info' },
  wifi_deploy: { label: 'Wi-Fi deploy', tone: 'info' },
  charging_deploy: { label: 'Charging deploy', tone: 'info' },
  mms_deploy: { label: 'MMS deploy', tone: 'info' },
  addresses: { label: 'Service addresses', tone: 'info' },
  rollback: { label: 'Rollback', tone: 'neutral' },
  external: { label: 'Changed outside EasyIMS', tone: 'warn' },
  initial: { label: 'First seen', tone: 'neutral' },
  upgrade: { label: 'Package upgrade', tone: 'neutral' },
}

/** What made a component version. */
export function versionSource(source: string): SourceInfo {
  return versionSources[source] ?? { label: source, tone: 'neutral' }
}

/** What made one file revision. */
export function revisionSource(source: string, component: string, restorable: boolean): SourceInfo {
  switch (source) {
    case 'easyims':
      return { label: 'EasyIMS', tone: 'accent' }
    case 'base':
      return restorable
        ? { label: component === 'asterisk' ? 'PSTN deploy' : component === 'tas' || component === 'mmtel' ? 'MMTel deploy' : 'IMS deploy', tone: 'info' }
        : { label: 'IMS rendering', tone: 'neutral' }
    case 'restore':
      return { label: 'Rollback', tone: 'neutral' }
    case 'external':
      return { label: 'outside EasyIMS', tone: 'warn' }
    case 'initial':
      return { label: 'first seen', tone: 'neutral' }
    case 'upgrade':
      return { label: 'upgrade', tone: 'neutral' }
  }
  return { label: source, tone: 'neutral' }
}

/** "a.cfg, b.cfg and 3 more" */
export function fileSummary(rels: string[], max = 2): string {
  if (rels.length === 0) return 'no files'
  const names = rels.slice(0, max).join(', ')
  const more = rels.length - max
  return more > 0 ? `${names} and ${more} more` : names
}

/**
 * The newest restorable revision of a file: its live state as last recorded.
 * Rolling back to it changes nothing unless the file changed since.
 */
export function currentRevisionId(revs: { id: number; restorable: boolean }[]): number | undefined {
  let best: number | undefined
  for (const r of revs) if (r.restorable && (best === undefined || r.id > best)) best = r.id
  return best
}

export interface RollbackChoice {
  overwriteExternal: boolean
  draft?: 'keep' | 'discard'
}

interface PreviewLike {
  blockers?: string[]
  files: unknown[]
  external: boolean
  draft_files?: string[]
}

/** Why the rollback can't be confirmed yet ('' when it can). */
export function rollbackBlocked(p: PreviewLike, c: RollbackChoice): string {
  if (p.blockers?.length) return p.blockers[0]
  if (p.files.length === 0) return 'Nothing to roll back'
  if (p.external && !c.overwriteExternal) return 'Confirm overwriting the changes made outside EasyIMS'
  if (p.draft_files?.length && !c.draft) return 'Choose what happens to the unapplied draft edits'
  return ''
}

/** The live sha256 of each file the preview showed, for the rollback request. */
export function expectFrom(files: { path: string; live_sha: string }[]): Record<string, string> {
  const out: Record<string, string> = {}
  for (const f of files) out[f.path] = f.live_sha
  return out
}

/** "Roll back & restart" / "& reload" / "" for the confirm button. */
export function actionSuffix(action?: string): string {
  return action === 'restart' ? ' & restart' : action === 'reload' ? ' & reload' : ''
}

// Settings histories (/history/{kind}): the deployed IMS configuration and
// the structured settings that aren't configuration files.

export type SettingsKind = 'site' | 'network' | 'tracing' | 'logship' | 'auth' | 'packetcore' | 'chargingrecords' | 'callrecords'

const settingsSources: Record<string, SourceInfo> = {
  initial: { label: 'Before history', tone: 'neutral' },
  save: { label: 'Saved', tone: 'accent' },
  apply: { label: 'Applied', tone: 'accent' },
  rollback: { label: 'Rollback', tone: 'neutral' },
  ims_deploy: { label: 'IMS deploy', tone: 'info' },
  pstn_deploy: { label: 'PSTN deploy', tone: 'info' },
  sms_deploy: { label: 'SMS deploy', tone: 'info' },
  mmtel_deploy: { label: 'MMTel deploy', tone: 'info' },
  wifi_deploy: { label: 'Wi-Fi deploy', tone: 'info' },
  charging_deploy: { label: 'Charging deploy', tone: 'info' },
  mms_deploy: { label: 'MMS deploy', tone: 'info' },
  addresses_apply: { label: 'Service addresses', tone: 'info' },
  live_snapshot: { label: 'In force before a change', tone: 'neutral' },
  auto_rollback: { label: 'Automatic rollback', tone: 'warn' },
}

/** What made a settings version. */
export function settingsSource(source: string): SourceInfo {
  return settingsSources[source] ?? { label: source, tone: 'neutral' }
}

export interface SettingsPreviewLike {
  unchanged: boolean
  blockers: string[]
  problems: string[]
  warnings: string[]
  draft_differs: boolean
  missing_secrets: string[]
}

/**
 * Why a settings rollback can't be confirmed yet ('' when it can): blockers
 * and failed checks stop it; warnings need acknowledging; an undeployed IMS
 * setup draft needs a choice.
 */
export function settingsRollbackBlocked(p: SettingsPreviewLike, ack: boolean, draft: '' | 'keep' | 'replace'): string {
  if (p.unchanged) return 'This version is what is in force.'
  if (p.missing_secrets.length) return 'The version uses secrets that no longer exist.'
  if (p.blockers.length) return p.blockers[0]
  if (p.problems.length) return "The version doesn't pass today's checks."
  if (p.warnings.length && !ack) return 'Acknowledge the warnings first.'
  if (p.draft_differs && !draft) return 'Choose what happens to the IMS setup draft.'
  return ''
}

/** "2:05" */
export function countdown(seconds: number): string {
  const s = Math.max(0, Math.floor(seconds))
  return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, '0')}`
}

const mineKey = 'easyims.mine-changes'

function mineIds(): string[] {
  try {
    const v = JSON.parse(localStorage.getItem(mineKey) ?? '[]')
    return Array.isArray(v) ? v.filter((x) => typeof x === 'string') : []
  } catch {
    return []
  }
}

/**
 * markChangeMine notes that this browser started a change that waits for
 * confirmation (network, service addresses, a rollback), so its prompt can
 * tell it from one started in another session.
 */
export function markChangeMine(id: string) {
  localStorage.setItem(mineKey, JSON.stringify([id, ...mineIds().filter((x) => x !== id)].slice(0, 20)))
}

/** isChangeMine: whether this browser started the change. */
export function isChangeMine(id: string) {
  return mineIds().includes(id)
}
