import type { ReactNode } from 'react'
import { useAuthStore } from './store'

/** true when the current user holds the permission. */
export function useCan(permission: string): boolean {
  return useAuthStore((s) => s.user?.permissions.includes(permission) ?? false)
}

/** true when the user may act on a resource: owns it (`perm`) or holds `perm:any`. */
export function useCanAccess(permission: string, ownerId: string | undefined): boolean {
  return useAuthStore((s) => {
    const u = s.user
    if (!u) return false
    if (u.permissions.includes(`${permission}:any`)) return true
    return u.permissions.includes(permission) && u.id === ownerId
  })
}

/** Renders children only when the user holds the permission. */
export function Can({
  permission,
  children,
  fallback = null,
}: {
  permission: string
  children: ReactNode
  fallback?: ReactNode
}) {
  return useCan(permission) ? <>{children}</> : <>{fallback}</>
}
