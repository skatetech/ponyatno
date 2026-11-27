import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { BrowserRouter } from 'react-router'
import { ErrorBoundary } from '@/app/error-boundary'
import { Providers } from '@/app/providers'
import { AppRoutes } from '@/app/router'
import './index.css'

const miniApp = window.location.pathname === '/mini-app' || window.location.pathname.startsWith('/mini-app/')
async function start() {
  if (miniApp) {
    const sdk = document.createElement('script')
    sdk.src = 'https://telegram.org/js/telegram-web-app.js'
    await new Promise<void>((resolve) => {
      const timeout = window.setTimeout(resolve, 2500)
      const finish = () => {
        window.clearTimeout(timeout)
        resolve()
      }
      sdk.addEventListener('load', finish, { once: true })
      sdk.addEventListener('error', finish, { once: true })
      document.head.appendChild(sdk)
    })
  }

  createRoot(document.getElementById('root')!).render(
    <StrictMode>
      <ErrorBoundary>
        <Providers>
          <BrowserRouter basename={miniApp ? '/mini-app' : undefined}>
            <AppRoutes />
          </BrowserRouter>
        </Providers>
      </ErrorBoundary>
    </StrictMode>,
  )
}

void start()
