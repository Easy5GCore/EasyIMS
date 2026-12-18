// Drafts follow the live file: when a file changed outside EasyIMS after the
// draft was started, the server merges the draft's edits onto it, and where
// both changed the same lines it asks per conflict. Pure helpers for the
// review dialog, so node --test can run them.

export type Choice = 'live' | 'mine'

export interface ConflictLike {
  id: string
}

export interface ReviewFileLike {
  path: string
  rebased?: boolean
  conflicts?: ConflictLike[] | null
}

/** Answers per file path and conflict id. */
export type Choices = Record<string, Record<string, Choice>>

export const REBASED_NOTE =
  'This file was changed outside EasyIMS after you started editing; your edits were merged onto it.'

/** Whether any file of the review was merged onto an outside change. */
export function anyRebased(files: ReviewFileLike[] | null | undefined): boolean {
  return (files ?? []).some((f) => f.rebased)
}

/** The conflicts a review lists, over all files. */
export function conflictCount(files: ReviewFileLike[] | null | undefined): number {
  return (files ?? []).reduce((n, f) => n + (f.conflicts?.length ?? 0), 0)
}

/** The answer to a conflict: the hand-edited live lines unless the admin chose their own. */
export function choiceFor(choices: Choices, path: string, id: string): Choice {
  return choices[path]?.[id] ?? 'live'
}

/** Sets one answer. */
export function withChoice(choices: Choices, path: string, id: string, c: Choice): Choices {
  return { ...choices, [path]: { ...choices[path], [id]: c } }
}

/**
 * The resolutions sent with an apply: an explicit answer for every conflict
 * (keeping the live lines by default), or undefined when there are none.
 */
export function resolutionsFor(files: ReviewFileLike[] | null | undefined, choices: Choices): Choices | undefined {
  const out: Choices = {}
  for (const f of files ?? []) {
    for (const c of f.conflicts ?? []) {
      out[f.path] = { ...out[f.path], [c.id]: choiceFor(choices, f.path, c.id) }
    }
  }
  return Object.keys(out).length ? out : undefined
}
