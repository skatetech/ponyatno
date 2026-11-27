import { Boxes, type LucideIcon } from 'lucide-react'

/**
 * The single place to rebrand the product: name, tagline, logo and colours.
 * Colours are any CSS colour; they override --primary / --ring from index.css.
 */
export const brand: {
  name: string
  tagline: string
  description: string
  logo: LucideIcon
  colors: { light: { primary: string }; dark: { primary: string } }
} = {
  name: 'Boilerplate',
  tagline: 'Хакатон-шаблон: сайт, API и AI за один вечер',
  description:
    'Auth, роли и права, фоновые задачи, чат со стримингом, RAG по документам и MCP tools — всё уже работает.',
  logo: Boxes,
  colors: {
    light: { primary: 'oklch(0.51 0.23 277)' },
    dark: { primary: 'oklch(0.68 0.17 277)' },
  },
}

/** Applies brand colours and the document title. Called once at startup and on theme change. */
export function applyBrand(theme: 'light' | 'dark') {
  const root = document.documentElement
  root.style.setProperty('--primary', brand.colors[theme].primary)
  root.style.setProperty('--ring', brand.colors[theme].primary)
  document.title = brand.name
}
