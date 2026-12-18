import type { EventRow, Lot, Match, Stats } from '../types'
import { ago, hoursLabel, kes, kg } from '../format'

export function StatsStrip({ stats }: { stats: Stats | null }) {
  const items: [string, string][] = stats
    ? [
        ['Produce waiting', kg(stats.open_kg)],
        ['Delivered', kg(stats.delivered_kg)],
        ['Spoiled', kg(stats.spoiled_kg)],
        ['Lots running low', String(stats.lots_at_risk)],
        ['Held in escrow', kes(stats.escrow_held_kes)],
        ['Paid out', kes(stats.paid_out_kes)],
        ['Vehicles free', String(stats.vehicles_free)],
      ]
    : []
  return (
    <dl className="stats">
      {items.map(([label, value]) => (
        <div key={label} className={label === 'Spoiled' && stats && stats.spoiled_kg > 0 ? 'bad' : ''}>
          <dd>{value}</dd>
          <dt>{label}</dt>
        </div>
      ))}
    </dl>
  )
}

function riskTone(risk: number) {
  return risk >= 0.7 ? 'rot' : risk >= 0.4 ? 'ripe' : 'fresh'
}

function ShelfBar({ lot }: { lot: Lot }) {
  const used = Math.min(1, Math.max(0, 1 - lot.hours_left / lot.shelf_life_hours))
  const done = lot.status === 'spoiled' || lot.status === 'delivered'
  return (
    <div
      className={`shelf ${done ? 'done' : riskTone(lot.risk)}`}
      role="img"
      aria-label={`${Math.round(used * 100)} percent of shelf life used`}
    >
      <span style={{ width: `${(lot.status === 'spoiled' ? 1 : used) * 100}%` }} />
    </div>
  )
}

export function LotsPanel({ lots, onStore }: { lots: Lot[]; onStore: (id: string) => void }) {
  return (
    <section>
      <h2>Produce, most urgent first</h2>
      {lots.length === 0 && <p className="empty">No produce listed yet. Use List produce to add the first lot.</p>}
      <ul className="rows">
        {lots.map((l) => (
          <li key={l.id} className={l.status === 'spoiled' || l.status === 'delivered' ? 'muted' : ''}>
            <div className="line">
              <strong>{l.crop}</strong>
              <span>
                {kg(l.remaining_kg)} of {kg(l.quantity_kg)}
              </span>
              <span className="chip">Grade {l.grade}</span>
            </div>
            <ShelfBar lot={l} />
            <div className="line sub">
              <span>{l.farmer}</span>
              <span className={`time ${riskTone(l.risk)}`}>
                {l.status === 'spoiled' ? 'Spoiled' : l.status === 'delivered' ? 'Delivered' : hoursLabel(l.hours_left)}
              </span>
              {l.stored_at && <span className="chip cold">In {l.stored_at}</span>}
              {l.status === 'open' && !l.stored_at && l.remaining_kg > 0 && (
                <button className="link" onClick={() => onStore(l.id)}>
                  Move to cold room
                </button>
              )}
            </div>
          </li>
        ))}
      </ul>
    </section>
  )
}

const STATUS_LABEL: Record<Match['status'], string> = {
  proposed: 'Awaiting transporter',
  accepted: 'Ready for pickup',
  picked_up: 'On the road',
  delivered: 'Delivered',
  cancelled: 'Cancelled',
}

type Action = 'accept' | 'pickup' | 'deliver' | 'decline'

export function MatchesPanel({ matches, onAction }: { matches: Match[]; onAction: (id: string, a: Action) => void }) {
  return (
    <section>
      <h2>Matches and dispatch</h2>
      {matches.length === 0 && (
        <p className="empty">No matches yet. The matcher pairs produce with orders every few seconds.</p>
      )}
      <ul className="rows">
        {matches.map((m) => (
          <li key={m.id} className={m.status === 'delivered' || m.status === 'cancelled' ? 'muted' : ''}>
            <div className="line">
              <strong>
                {kg(m.quantity_kg)} {m.crop}
              </strong>
              <span>{kes(m.amount_kes)}</span>
              <span className={`chip st-${m.status}`}>{STATUS_LABEL[m.status]}</span>
            </div>
            <div className="line sub">
              <span>
                {m.farmer} to {m.buyer}
              </span>
              <span>
                {Math.round(m.distance_km)} km, about {m.eta_hours < 1 ? '<1' : Math.round(m.eta_hours)} h
              </span>
            </div>
            <div className="line sub">
              <span>{m.transporter ?? 'Waiting for a free vehicle'}</span>
              {m.escrow_status && <span className="chip">Escrow {m.escrow_status}</span>}
              <span className="actions">
                {m.status === 'proposed' && (
                  <>
                    <button disabled={!m.transporter} onClick={() => onAction(m.id, 'accept')}>
                      Accept and request payment
                    </button>
                    <button className="quiet" onClick={() => onAction(m.id, 'decline')}>
                      Decline
                    </button>
                  </>
                )}
                {m.status === 'accepted' && (
                  <>
                    <button onClick={() => onAction(m.id, 'pickup')}>Mark picked up</button>
                    <button className="quiet" onClick={() => onAction(m.id, 'decline')}>
                      Cancel
                    </button>
                  </>
                )}
                {m.status === 'picked_up' && <button onClick={() => onAction(m.id, 'deliver')}>Confirm delivery</button>}
              </span>
            </div>
          </li>
        ))}
      </ul>
    </section>
  )
}

function describe(e: EventRow): { text: string; tone: string } {
  const p = e.payload
  const s = (k: string) => String(p[k] ?? '')
  const n = (k: string) => Math.round(Number(p[k] ?? 0)).toLocaleString('en-KE')
  switch (e.subject) {
    case 'lot.listed': return { text: `${s('farmer')} listed ${n('kg')} kg ${s('crop')}`, tone: '' }
    case 'order.placed': return { text: `${s('buyer')} wants ${n('kg')} kg ${s('crop')}`, tone: '' }
    case 'match.proposed': return { text: `Matched ${n('kg')} kg ${s('crop')} at KES ${n('price_per_kg')} per kg`, tone: '' }
    case 'match.dispatched': return { text: 'A vehicle was assigned to a waiting match', tone: '' }
    case 'match.accepted': return { text: `Transporter accepted ${n('kg')} kg`, tone: '' }
    case 'match.cancelled': return { text: `Match cancelled, ${n('kg')} kg back in the pool`, tone: 'warn' }
    case 'pickup.completed': return { text: `Picked up ${n('kg')} kg`, tone: '' }
    case 'delivery.confirmed': return { text: `Delivered ${n('kg')} kg`, tone: 'good' }
    case 'payment.prompted': return { text: `M-Pesa payment prompt sent for KES ${n('amount_kes')}`, tone: '' }
    case 'payment.held': return { text: `KES ${n('amount_kes')} confirmed and held in escrow`, tone: '' }
    case 'payment.failed': return { text: `M-Pesa payment failed for KES ${n('amount_kes')}`, tone: 'bad' }
    case 'payment.payout_pending': return { text: `KES ${n('amount_kes')} awaiting farmer/transporter payout`, tone: 'warn' }
    case 'payment.refund_pending': return { text: `KES ${n('amount_kes')} awaiting refund settlement`, tone: 'warn' }
    case 'payment.refund_required': return { text: `KES ${n('amount_kes')} was collected after cancellation and needs refund settlement`, tone: 'bad' }
    case 'payment.released': return { text: `KES ${n('amount_kes')} paid out`, tone: 'good' }
    case 'payment.refunded': return { text: `KES ${n('amount_kes')} refunded`, tone: 'warn' }
    case 'storage.reserved': return { text: `${n('kg')} kg ${s('crop')} moved to ${s('warehouse')}`, tone: '' }
    case 'lot.at_risk': return { text: `${s('crop')} lot is running low on time, ${n('hours_left')} h left`, tone: 'warn' }
    case 'lot.spoiled': return { text: `${n('kg')} kg ${s('crop')} spoiled`, tone: 'bad' }
    default: return { text: e.subject, tone: '' }
  }
}

export function ActivityPanel({ events }: { events: EventRow[] }) {
  return (
    <section>
      <h2>Activity</h2>
      {events.length === 0 && <p className="empty">Events from every service appear here as they happen.</p>}
      <ul className="feed">
        {events.map((e) => {
          const d = describe(e)
          return (
            <li key={e.id} className={d.tone}>
              <span>{d.text}</span>
              <time>{ago(e.created_at)}</time>
            </li>
          )
        })}
      </ul>
    </section>
  )
}
