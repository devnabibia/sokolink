import { useEffect, useState } from 'react'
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

  async function queryStatus(item: Settlement) {
    setBusy(item.match_id); setError('')
    try { await api.queryB2CStatus(item.match_id); await load() }
    catch (e) { setError(e instanceof Error ? e.message : 'Could not check transaction status') }
    finally { setBusy('') }
  }

  async function confirmCompleted(item: Settlement) {
    const reference = (references[item.match_id] || '').trim()
    if (!reference) { setError('Enter the M-Pesa receipt before confirming.'); return }
    setBusy(item.match_id); setError('')
    try { await api.confirmSettlement(item.match_id, reference); setReferences(current => ({ ...current, [item.match_id]: '' })); await load() }
    catch (e) { setError(e instanceof Error ? e.message : 'Could not confirm settlement') }
    finally { setBusy('') }
  }

  async function dispatch(item: Settlement) {
    setBusy(item.match_id); setError('')
    try { await api.dispatchB2C(item.match_id); await load() }
    catch (e) { setError(e instanceof Error ? e.message : 'B2C request failed') }
    finally { setBusy('') }
  }

  return (
    <main>
      <section>
        <h2>Settlement reconciliation</h2>
        <p className="hint">Send approved B2C payouts to farmers and refunds to buyers. Escrow updates only after Safaricom confirms the transfer.</p>
        <button type="button" onClick={() => void load()} disabled={loading || !!busy}>Refresh settlements</button>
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
              <div className="line sub">
                <span>B2C status: {item.b2c_status || 'not sent'}</span>
                {item.b2c_transaction_id && <span>Receipt: {item.b2c_transaction_id}</span>}
              </div>
              {item.status_query_description && <p className="hint">Safaricom status: {item.status_query_description}</p>}
              {item.status_query_receipt && <p className="hint">Verified receipt: {item.status_query_receipt}{item.status_query_amount_kes ? ` · KES ${item.status_query_amount_kes}` : ""}</p>}
              {item.status_query_status === 'result_received' && item.status_query_transaction_status?.toLowerCase() === 'completed' && !!item.status_query_receipt && <div className="line">
                <input aria-label="M-Pesa receipt reference" placeholder="M-Pesa receipt" value={references[item.match_id] || ''} onChange={event => setReferences(current => ({ ...current, [item.match_id]: event.target.value }))} />
                <button type="button" disabled={busy === item.match_id || !(references[item.match_id] || '').trim()} onClick={() => void confirmCompleted(item)}>Confirm completed transfer</button>
              </div>}
              <div className="line">
                {['accepted','submission_unknown','timed_out'].includes(item.b2c_status || '') && <button type="button" disabled={busy === item.match_id || ['submitting','accepted'].includes(item.status_query_status || '')} onClick={() => void queryStatus(item)}>{busy === item.match_id ? 'Checking…' : 'Check M-Pesa status'}</button>}
                <button type="button" disabled={busy === item.match_id || ['accepted','submitting','submission_unknown','timed_out'].includes(item.b2c_status || '')} onClick={() => void dispatch(item)}>
                  {busy === item.match_id ? 'Sending…' : item.b2c_status === 'failed' || item.b2c_status === 'rejected' ? 'Retry B2C payment' : 'Send B2C payment'}
                </button>
                {['accepted','submitting','submission_unknown','timed_out'].includes(item.b2c_status || '') && <span className="hint">Awaiting Safaricom confirmation. Do not send again.</span>}
              </div>
            </li>
          ))}
        </ul>
      </section>
    </main>
  )
}
