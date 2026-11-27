import { useEffect } from 'react'
import { create } from 'zustand'
import { applyBrand } from '@/shared/config/brand'

type Theme = 'light' | 'dark'

const STORAGE_KEY = 'theme' // UI preference only; never tokens

function initial(): Theme {
  try {
    const saved = localStorage.getItem(STORAGE_KEY)
    if (saved === 'light' || saved === 'dark') return saved
  } catch {
    // storage may be blocked
  }
  return typeof matchMedia === 'function' && matchMedia('(prefers-color-scheme: dark)').matches
    ? 'dark'
    : 'light'
}

const useThemeStore = create<{ theme: Theme; toggle: () => void }>((set) => ({
  theme: initial(),
  toggle: () => set((s) => ({ theme: s.theme === 'dark' ? 'light' : 'dark' })),
}))

export function useTheme() {
  const { theme, toggle } = useThemeStore()
  useEffect(() => {
    document.documentElement.classList.toggle('dark', theme === 'dark')
    applyBrand(theme)
    try {
      localStorage.setItem(STORAGE_KEY, theme)
    } catch {
      // ignore
    }
  }, [theme])
  return { theme, toggle }
}
