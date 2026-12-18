import type { Crop, EventRow, Lot, Match, Order, Stats, Transporter, Warehouse } from './types'

async function call<T>(path: string, method = 'GET', body?: unknown, idempotent = false): Promise<T> {
  const headers: Record<string, string> = { 'Content-Type': 'application/json' }
  if (idempotent) headers['Idempotency-Key'] = crypto.randomUUID()
  const res = await fetch('/api' + path, { method, headers, body: body ? JSON.stringify(body) : undefined })
  if (res.status === 204) return undefined as T
  const data = await res.json().catch(() => ({}))
  if (!res.ok) throw new Error((data as { error?: string }).error ?? res.statusText)
  return data as T
}

export const api = {
  crops: () => call<Crop[]>('/crops'),
  stats: () => call<Stats>('/stats'),
  lots: () => call<Lot[]>('/lots'),
  orders: () => call<Order[]>('/orders'),
  matches: () => call<Match[]>('/matches'),
  transporters: () => call<Transporter[]>('/transporters'),
  warehouses: () => call<Warehouse[]>('/warehouses'),
  events: () => call<EventRow[]>('/events'),
  createLot: (b: unknown) => call<{ id: string }>('/lots', 'POST', b, true),
  createOrder: (b: unknown) => call<{ id: string }>('/orders', 'POST', b, true),
  createTransporter: (b: unknown) => call<{ id: string }>('/transporters', 'POST', b, true),
  coldStore: (lotId: string) => call<{ warehouse: string }>(`/lots/${lotId}/store`, 'POST'),
  matchAction: (id: string, action: 'accept' | 'pickup' | 'deliver' | 'decline') =>
    call<unknown>(`/matches/${id}/${action}`, 'POST'),
}
