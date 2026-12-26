import createClient, { type Middleware } from 'openapi-fetch'
import type { components, paths } from '@/api/schema'
import { appPath, withBase } from './env'

export type Schemas = components['schemas']
export type Me = Schemas['MeBody']
export type ComponentInfo = Schemas['ComponentInfo']
export type ManagedFile = Schemas['ManagedFile']
export type FileContent = Schemas['FileContent']
export type Setting = Schemas['Setting']
export type Review = Schemas['Review']
export type FileChange = Schemas['FileChange']
export type Job = Schemas['Job']
export type JobEvent = Schemas['Event']
export type JobFile = Schemas['ChangedFile']
export type JobFileContent = Schemas['ChangedFileContent']
export type JobStats = Schemas['Stats']
export type ServiceInfo = Schemas['ServiceInfo']
export type JournalEntry = Schemas['JournalEntry']
export type AuditRecord = Schemas['Record']
export type User = Schemas['User']
export type Role = Schemas['Role']
export type RevisionMeta = Schemas['RevisionMeta']
export type Change = Schemas['Change']
export type CatalogEntry = Schemas['Entry']
export type CatalogDocs = Schemas['CatalogDocs']
export type FileCatalog = Schemas['FileCatalog']
export type UnsetItem = Schemas['UnsetItem']
export type ModuleState = Schemas['ModuleState']

let csrfToken = ''
export function setCsrf(token: string | undefined) {
  csrfToken = token ?? ''
}

/** ApiError carries the server's problem detail. */
export class ApiError extends Error {
  status: number
  detail: string
  constructor(status: number, detail: string) {
    super(detail)
    this.status = status
    this.detail = detail
  }
}

/** appHeaders adds what the app sends with a session request: the CSRF token on writes. */
export function appHeaders(method: string, headers: Headers) {
  if (!['GET', 'HEAD', 'OPTIONS'].includes(method.toUpperCase()) && csrfToken) {
    headers.set('X-CSRF-Token', csrfToken)
  }
}

const csrf: Middleware = {
  onRequest({ request }) {
    appHeaders(request.method, request.headers)
    return request
  },
}

export const api = createClient<paths>({ baseUrl: withBase('/api/v1'), credentials: 'same-origin' })
api.use(csrf)

type Result<T> = { data?: T; error?: unknown; response: Response }

/** unwrap returns data or throws an ApiError with the server's message. */
export async function unwrap<T>(p: Promise<Result<T>>): Promise<T> {
  const { data, error, response } = await p
  if (!response.ok) {
    const e = error as { detail?: string; title?: string; errors?: { message?: string; location?: string }[] } | undefined
    let msg = e?.detail || e?.title || response.statusText || `HTTP ${response.status}`
    if (e?.errors?.length) {
      msg += ': ' + e.errors.map((x) => [x.location, x.message].filter(Boolean).join(' ')).join('; ')
    }
    const here = appPath(location.pathname)
    if (response.status === 401 && !here.startsWith('/login') && !here.startsWith('/setup')) {
      window.dispatchEvent(new CustomEvent('easyims:unauthorized'))
    }
    throw new ApiError(response.status, msg)
  }
  return data as T
}

export function errorMessage(e: unknown): string {
  if (e instanceof ApiError) return e.detail
  if (e instanceof Error) return e.message
  return String(e)
}
