export type Grade = 'A' | 'B' | 'C'

export interface Crop { name: string; shelf_life_hours: number; ref_price_kes: number }

export interface Lot {
  id: string; farmer: string; crop: string; quantity_kg: number; remaining_kg: number
  grade: Grade; status: 'open' | 'matched' | 'in_transit' | 'delivered' | 'spoiled'
  harvested_at: string; expires_at: string; risk: number; stored_at: string | null
  hours_left: number; shelf_life_hours: number
}

export interface Order {
  id: string; buyer: string; crop: string; quantity_kg: number; remaining_kg: number
  filled_kg: number; max_price_per_kg: number; min_grade: Grade; status: string; needed_by: string
}

export interface Match {
  id: string; status: 'proposed' | 'accepted' | 'picked_up' | 'delivered' | 'cancelled'
  crop: string; quantity_kg: number; price_per_kg: number; amount_kes: number
  distance_km: number; eta_hours: number; farmer: string; buyer: string
  transporter: string | null; escrow_status: 'pending' | 'held' | 'failed' | 'payout_pending' | 'released' | 'refund_pending' | 'refunded' | 'cancelled' | null
}

export interface Transporter {
  id: string; name: string; phone: string; vehicle: string; capacity_kg: number
  available: boolean; lat: number; lng: number
}

export interface Warehouse {
  id: string; name: string; capacity_kg: number; reserved_kg: number; cold: boolean
}

export interface Stats {
  open_kg: number; delivered_kg: number; spoiled_kg: number; lots_at_risk: number
  escrow_held_kes: number; paid_out_kes: number; vehicles_free: number
}

export interface EventRow { id: number; subject: string; payload: Record<string, unknown>; created_at: string }

export interface Hub { name: string; lat: number; lng: number }
export const HUBS: Hub[] = [
  { name: 'Kisumu', lat: -0.0917, lng: 34.768 },
  { name: 'Kakamega', lat: 0.2827, lng: 34.7519 },
  { name: 'Eldoret', lat: 0.5143, lng: 35.2698 },
  { name: 'Nakuru', lat: -0.3031, lng: 36.08 },
  { name: 'Nairobi', lat: -1.2833, lng: 36.8219 },
]
