import { useCallback, useEffect, useState } from 'react'
import { api } from './api'
import type { Crop, EventRow, Lot, Match, Order, Stats, Transporter, Warehouse } from './types'

interface Board {
  crops: Crop[]; stats: Stats | null; lots: Lot[]; orders: Order[]; matches: Match[]
  transporters: Transporter[]; warehouses: Warehouse[]; events: EventRow[]
}

const empty: Board = { crops: [], stats: null, lots: [], orders: [], matches: [], transporters: [], warehouses: [], events: [] }

/** Polls every few seconds. Swap for SSE/WebSocket once the event volume justifies it. */
export function useBoard(intervalMs = 4000) {
  const [board, setBoard] = useState<Board>(empty)
  const [error, setError] = useState<string | null>(null)

  const refresh = useCallback(async () => {
    try {
      const [crops, stats, lots, orders, matches, transporters, warehouses, events] = await Promise.all([
        api.crops(), api.stats(), api.lots(), api.orders(), api.matches(),
        api.transporters(), api.warehouses(), api.events(),
      ])
      setBoard({ crops, stats, lots, orders, matches, transporters, warehouses, events })
      setError(null)
    } catch (e) {
      setError(e instanceof Error ? e.message : 'Cannot reach the API')
    }
  }, [])

  useEffect(() => {
    refresh()
    const t = setInterval(refresh, intervalMs)
    return () => clearInterval(t)
  }, [refresh, intervalMs])

  return { board, error, refresh }
}
