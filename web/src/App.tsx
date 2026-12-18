import { useEffect, useState } from 'react'
import { api } from './api'
import { useBoard } from './useBoard'
import { ActivityPanel, LotsPanel, MatchesPanel, StatsStrip } from './components/Board'
import { ListLotForm, PostOrderForm } from './components/Forms'
import { Fleet } from './components/Fleet'

type Tab = 'board' | 'lot' | 'order' | 'fleet'
const TABS: [Tab, string][] = [
  ['board', 'Board'],
  ['lot', 'List produce'],
  ['order', 'Post demand'],
  ['fleet', 'Fleet and storage'],
]

export default function App() {
  const { board, error, refresh } = useBoard()
  const [tab, setTab] = useState<Tab>('board')
  const [toast, setToast] = useState<{ text: string; bad: boolean } | null>(null)

  useEffect(() => {
    if (!toast) return
    const t = setTimeout(() => setToast(null), 5000)
    return () => clearTimeout(t)
  }, [toast])

  const ok = (text: string) => { setToast({ text, bad: false }); refresh() }
  const bad = (text: string) => setToast({ text, bad: true })

  async function run(fn: () => Promise<unknown>, success: string) {
    try { await fn(); ok(success) } catch (e) { bad(e instanceof Error ? e.message : 'Something went wrong') }
  }

  return (
    <div className="app">
      <header>
        <div>
          <h1>SokoLink</h1>
          <p>Moving produce to buyers before the shelf-life clock runs out.</p>
        </div>
        <nav aria-label="Sections">
          {TABS.map(([id, label]) => (
            <button key={id} className={tab === id ? 'tab on' : 'tab'} aria-current={tab === id} onClick={() => setTab(id)}>
              {label}
            </button>
          ))}
        </nav>
      </header>

      {error && <div className="banner" role="alert">Cannot reach the API ({error}). Retrying every few seconds.</div>}
      <div className={toast ? (toast.bad ? 'toast bad' : 'toast') : 'toast hidden'} role="status" aria-live="polite">
        {toast?.text}
      </div>

      {tab === 'board' && (
        <main>
          <StatsStrip stats={board.stats} />
          <div className="grid">
            <LotsPanel lots={board.lots} onStore={(id) => run(() => api.coldStore(id), 'Lot moved to a cold room.')} />
            <MatchesPanel
              matches={board.matches}
              onAction={(id, action) =>
                run(() => api.matchAction(id, action), {
                  accept: 'Accepted. Payment is held in escrow.',
                  pickup: 'Marked as picked up.',
                  deliver: 'Delivery confirmed and payment released.',
                  decline: 'Match cancelled and quantities returned.',
                }[action])
              }
            />
            <ActivityPanel events={board.events} />
          </div>
        </main>
      )}
      {tab === 'lot' && <main className="narrow"><ListLotForm crops={board.crops} onDone={ok} onError={bad} /></main>}
      {tab === 'order' && <main className="narrow"><PostOrderForm crops={board.crops} onDone={ok} onError={bad} /></main>}
      {tab === 'fleet' && (
        <main>
          <Fleet transporters={board.transporters} warehouses={board.warehouses} onDone={ok} onError={bad} />
        </main>
      )}
    </div>
  )
}
