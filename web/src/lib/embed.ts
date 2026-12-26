import { useEffect } from 'react'
import { useRouter, useRouterState } from '@tanstack/react-router'
import { appPath, embed, safeNavigatePath, withBase } from './env'

// The easy-app protocol between this app (embedded in EasyManager's console)
// and EasyManager. Same origin only: the proxy serves both from one origin.
//
//   from the app:        {source:"easy-app", type:"ready"|"route", path, title}
//                        {source:"easy-app", type:"auth"}   (a 401: sign in again)
//   from EasyManager:    {source:"easymanager", type:"navigate", path}

/** postToParent sends an easy-app message to the embedding page (nothing when not embedded). */
export function postToParent(msg: { type: 'ready' | 'route' | 'auth'; path?: string; title?: string }) {
  if (!embed || typeof window === 'undefined' || window.parent === window) return
  window.parent.postMessage({ source: 'easy-app', ...msg }, window.location.origin)
}

/** useEmbedBridge reports this app's route to EasyManager and follows its navigate requests. */
export function useEmbedBridge() {
  const router = useRouter()
  const route = useRouterState({ select: (s) => s.location.pathname + (s.location.searchStr ?? '') })
  useEffect(() => {
    if (!embed) return
    postToParent({ type: 'route', path: appPath(route), title: document.title })
  }, [route])
  useEffect(() => {
    if (!embed) return
    postToParent({ type: 'ready', path: appPath(location.pathname + location.search), title: document.title })
    const on = (e: MessageEvent) => {
      if (e.origin !== window.location.origin || e.source !== window.parent) return
      const d = e.data as { source?: string; type?: string; path?: unknown } | null
      if (d?.source !== 'easymanager' || d.type !== 'navigate') return
      const p = safeNavigatePath(d.path)
      if (p) void router.navigate({ href: withBase(p) })
    }
    window.addEventListener('message', on)
    return () => window.removeEventListener('message', on)
  }, [router])
}
