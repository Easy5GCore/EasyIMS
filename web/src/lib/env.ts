// How this page is served. EasyManager shows the app inside its own console
// through a reverse proxy: the server injects window.__EASY__ into
// index.html from the proxy's X-Forwarded-Prefix (base) and X-Easy-Embed
// (embed) headers. Standalone, base is "" and embed is false.

import { EMBED } from './base.ts'

declare global {
  interface Window {
    __EASY__?: { base?: string; embed?: boolean }
  }
}

const injected = typeof window === 'undefined' ? undefined : window.__EASY__

/** The path prefix the app is served under ("" or "/p/ims"), never ending in "/". */
export const base: string = /^\/[A-Za-z0-9/_-]{1,64}$/.test(injected?.base ?? '') ? injected!.base!.replace(/\/+$/, '') : ''

/** Embedded in EasyManager's console: no sidebar, no top bar, no sign-in page. */
export const embed: boolean = EMBED

/** withBase prefixes an absolute path of this app (an API, download or asset URL) with the base path. */
export function withBase(path: string): string {
  return base + path
}

/** appPath is the app route of a browser pathname: it drops the base path. */
export function appPath(pathname: string): string {
  return base && pathname.startsWith(base) ? pathname.slice(base.length) || '/' : pathname
}

/** safeNavigatePath accepts only a path of this app: one leading slash, no host. */
export function safeNavigatePath(p: unknown): string | undefined {
  if (typeof p !== 'string' || p.length > 1024 || !p.startsWith('/') || p.startsWith('//') || p.includes('\\')) return undefined
  return p
}
