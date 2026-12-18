import { useEffect, useState, type FormEvent } from 'react'
import { api, type Settlement } from '../api'
import { kes, kg } from '../format'

export function SettlementsPanel() {
  const [items, setItems] = useState<Settlement[]>([])
  const [error, setError] = useState('')
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState('')
  const [references, setReferences] = useState<Record<string, string>>({})

  async function load() {
    setLoading(true); setError('')
    try { setItems(await api.settlements()) }
    catch (e) { setError(e instanceof Error ? e.message : 'Could not load settlements') }
    finally { setLoading(false) }
  }
  useEffect(() => { void load() }, [])

  async function confirm(event: FormEvent, item: Settlement) {
    event.preventDefault()
    const reference = (references[item.match_id] || '').trim()
    if (!reference) return
    setBusy(item.match_id); setError('')
    try {
      await api.confirmSettlement(item.match_id, reference)
      setReferences(current => ({ ...current, [item.match_id]: '' }))
      await load()
    } catch (e) { setError(e instanceof Error ? e.message : 'Settlement confirmation failed') }
    finally { setBusy('') }
  }

  return (
    <main>
      <section>
        <h2>Settlement reconciliation</h2>
        <p className="hint">Record a payout or refund only after the transfer is visible in M-Pesa. This does not send money.</p>
        {error && <p className="auth-error" role="alert">{error}</p>}
        {loading && <p className="empty">Loading pending settlements…</p>}
        {!loading && items.length === 0 && <p className="empty">No settlements are waiting for reconciliation.</p>}
        <ul className="rows">
          {items.map(item => (
            <li key={item.match_id}>
              <div className="line">
                <strong>{item.kind === 'payout' ? 'Farmer payout' : 'Buyer refund'} · {item.crop}</strong>
                <span>{kes(item.amount_kes)}</span>
                <span className="chip">{item.status.replace('_', ' ')}</span>
              </div>
              <div className="line sub">
                <span>{item.recipient_name} · {item.recipient_phone_masked}</span>
                <span>{kg(item.quantity_kg)}</span>
              </div>
              <form className="line" onSubmit={event => void confirm(event, item)}>
                <label className="field">M-Pesa transaction reference
                  <input required minLength={5} maxLength={20} pattern="[A-Za-z0-9]{5,20}" value={references[item.match_id] || ''} onChange={event => setReferences(current => ({ ...current, [item.match_id]: event.target.value.toUpperCase() }))} placeholder="e.g. QWERTY12345" />
                </label>
                <button type="submit" disabled={busy === item.match_id}>{busy === item.match_id ? 'Recording…' : 'Confirm settlement'}</button>
              </form>
            </li>
          ))}
        </ul>
      </section>
    </main>
  )
}
