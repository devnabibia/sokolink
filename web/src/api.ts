import type { Crop, EventRow, Lot, Match, Order, Stats, Transporter, Warehouse } from './types'

export interface SessionUser { id: string; name: string; phone: string; email: string; role: string }
export interface Settlement {
  match_id: string; status: 'payout_pending' | 'refund_pending'; kind: 'payout' | 'refund'
  amount_kes: number; recipient_name: string; recipient_phone_masked: string; crop: string; quantity_kg: number
  b2c_status?: string; b2c_transaction_id?: string; status_query_status?: string; status_query_description?: string; status_query_receipt?: string; status_query_transaction_status?: string; status_query_amount_kes?: number
}
interface AuthResponse { token: string; user: SessionUser; expires_in: number }

const TOKEN_KEY = 'sokolink_token'
export function getToken() { return sessionStorage.getItem(TOKEN_KEY) }
export function clearSession() { sessionStorage.removeItem(TOKEN_KEY); sessionStorage.removeItem('sokolink_user') }
export function getSessionUser(): SessionUser | null {
  try { const value = sessionStorage.getItem('sokolink_user'); return value ? JSON.parse(value) as SessionUser : null } catch { return null }
}
function saveSession(data: AuthResponse) {
  sessionStorage.setItem(TOKEN_KEY, data.token)
  sessionStorage.setItem('sokolink_user', JSON.stringify(data.user))
  return data.user
}

async function call<T>(path: string, method = 'GET', body?: unknown, idempotent = false): Promise<T> {
  const headers: Record<string, string> = { 'Content-Type': 'application/json' }
  const token = getToken()
  if (token) headers.Authorization = `Bearer ${token}`
  if (idempotent) headers['Idempotency-Key'] = crypto.randomUUID()
  const res = await fetch('/api' + path, { method, headers, body: body ? JSON.stringify(body) : undefined })
  if (res.status === 204) return undefined as T
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error((data as { error?: string }).error ?? res.statusText)
  return data as T
}

export const api = {
  login: async (identifier: string, password: string) => saveSession(await call<AuthResponse>('/auth/login', 'POST', { identifier, password })),
  register: async (input: { name: string; phone: string; email: string; password: string; role: string }) =>
    saveSession(await call<AuthResponse>('/auth/register', 'POST', input)),
  crops: () => call<Crop[]>('/crops'),
  stats: () => call<Stats>('/stats'),
  lots: () => call<Lot[]>('/lots'),
  orders: () => call<Order[]>('/orders'),
  matches: () => call<Match[]>('/matches'),
  transporters: () => call<Transporter[]>('/transporters'),
  warehouses: () => call<Warehouse[]>('/warehouses'),
  events: () => call<EventRow[]>('/events'),
  settlements: () => call<Settlement[]>('/settlements'),
  confirmSettlement: (matchId: string, reference: string) =>
    call<{ status: string; amount_kes: number }>('/settlements/' + matchId + '/confirm', 'POST', { reference }),
  dispatchB2C: (matchId: string) =>
    call<{ status: string; attempt_id: string }>('/settlements/' + matchId + '/dispatch', 'POST'),
  queryB2CStatus: (matchId: string) =>
    call<{ status: string; message: string }>('/settlements/' + matchId + '/status-query', 'POST'),
  createLot: (b: unknown) => call<{ id: string }>('/lots', 'POST', b, true),
  createOrder: (b: unknown) => call<{ id: string }>('/orders', 'POST', b, true),
  createTransporter: (b: unknown) => call<{ id: string }>('/transporters', 'POST', b, true),
  coldStore: (lotId: string) => call<{ warehouse: string }>(`/lots/${lotId}/store`, 'POST'),
  matchAction: (id: string, action: 'accept' | 'pickup' | 'deliver' | 'decline') =>
    call<unknown>(`/matches/${id}/${action}`, 'POST'),
}
