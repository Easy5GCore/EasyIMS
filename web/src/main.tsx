import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'
import { RouterProvider } from '@tanstack/react-router'
import { Toaster } from 'sonner'
import { TooltipProvider } from '@/components/ui'
import { makeRouter } from '@/router'
import { ApiError } from '@/lib/api'
import './index.css'

const qc = new QueryClient({
  defaultOptions: {
    queries: {
      retry: (n, e) => !(e instanceof ApiError && e.status < 500) && n < 2,
      refetchOnWindowFocus: true,
    },
  },
})

const router = makeRouter(qc)

window.addEventListener('easyims:unauthorized', () => {
  qc.setQueryData(['me'], null)
  router.navigate({ href: `/login?next=${encodeURIComponent(location.pathname)}` })
})

createRoot(document.getElementById('root')!).render(
  <StrictMode>
    <QueryClientProvider client={qc}>
      <TooltipProvider>
        <RouterProvider router={router} />
        <Toaster
          theme="dark"
          position="bottom-right"
          toastOptions={{ classNames: { toast: '!bg-surface-2 !border-line-strong !text-fg', description: '!text-fg-muted' } }}
        />
      </TooltipProvider>
    </QueryClientProvider>
  </StrictMode>,
)
