import type { AuthUser } from './authApi.ts'

export function canDeleteUser(target: AuthUser, currentId: string, users: AuthUser[]) {
  return target.id !== currentId && users.filter(user => user.role === 'admin').length > 1
}
export function keyPayload(data: FormData) {
  const name = String(data.get('name') ?? '').trim()
  if (!name) throw new Error('Enter a key name.')
  const expiry = String(data.get('expiresAt') ?? '')
  if (expiry && (!Number.isFinite(Date.parse(expiry)) || Date.parse(expiry) <= Date.now())) throw new Error('Expiry must be a valid future date.')
  return { name, scopes: ['services:read'], repositories: [], ...(expiry ? { expiresAt: new Date(expiry).toISOString() } : {}) }
}
