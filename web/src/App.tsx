import { useEffect, useState, type FormEvent } from 'react'
import { api, clearSession, getSessionUser, type SessionUser } from './api'
import { useBoard } from './useBoard'
import { ActivityPanel, LotsPanel, MatchesPanel, StatsStrip } from './components/Board'
import { ListLotForm, PostOrderForm } from './components/Forms'
import { Fleet } from './components/Fleet'
import { SettlementsPanel } from './components/Settlements'

type Tab = 'board' | 'lot' | 'order' | 'fleet' | 'settlements'
const TABS: [Tab, string][] = [['board', 'Board'], ['lot', 'List produce'], ['order', 'Post demand'], ['fleet', 'Fleet and storage'], ['settlements', 'Settlements']]

function AuthScreen({ onAuthenticated }: { onAuthenticated: (user: SessionUser) => void }) {
  const [mode, setMode] = useState<'login' | 'register'>('login')
  const [name, setName] = useState('')
  const [phone, setPhone] = useState('')
  const [email, setEmail] = useState('')
  const [password, setPassword] = useState('')
  const [role, setRole] = useState('farmer')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  async function submit(event: FormEvent) {
    event.preventDefault(); setBusy(true); setError('')
    try {
      const user = mode === 'login'
        ? await api.login(phone, password)
        : await api.register({ name, phone, email, password, role })
      onAuthenticated(user)
    } catch (e) { setError(e instanceof Error ? e.message : 'Unable to authenticate') }
    finally { setBusy(false) }
  }

  return (
    <main className="auth-wrap">
      <form className="form auth-card" onSubmit={submit}>
        <div><h1>SokoLink</h1><p className="hint">Agricultural logistics for Kenya.</p></div>
        <h2>{mode === 'login' ? 'Welcome back' : 'Create your account'}</h2>
        {mode === 'register' && <>
          <label className="field">Full name<input required value={name} onChange={e => setName(e.target.value)} autoComplete="name" /></label>
          <label className="field">Account type<select value={role} onChange={e => setRole(e.target.value)}><option value="farmer">Farmer</option><option value="buyer">Buyer</option><option value="transporter">Transporter</option></select></label>
          <label className="field">Email (optional)<input type="email" value={email} onChange={e => setEmail(e.target.value)} autoComplete="email" /></label>
        </>}
        <label className="field">Phone number or email<input required value={phone} onChange={e => setPhone(e.target.value)} autoComplete="username" placeholder="+254..." /></label>
        <label className="field">Password<input required type="password" minLength={mode === 'register' ? 10 : undefined} value={password} onChange={e => setPassword(e.target.value)} autoComplete={mode === 'login' ? 'current-password' : 'new-password'} /></label>
        {error && <p className="auth-error" role="alert">{error}</p>}
        <button type="submit" disabled={busy}>{busy ? 'Please wait…' : mode === 'login' ? 'Sign in' : 'Create account'}</button>
        <p className="hint">{mode === 'login' ? 'New to SokoLink?' : 'Already have an account?'} <button type="button" className="link" onClick={() => { setMode(mode === 'login' ? 'register' : 'login'); setError('') }}>{mode === 'login' ? 'Create an account' : 'Sign in'}</button></p>
        <p className="auth-note">Use a password of at least 10 characters when registering.</p>
      </form>
    </main>
  )
}

export default function App() {
  const [user, setUser] = useState<SessionUser | null>(() => getSessionUser())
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
  async function run(fn: () => Promise<unknown>, success: string | ((result: unknown) => string)) {
    try { const result = await fn(); ok(typeof success === 'function' ? success(result) : success) }
    catch (e) { bad(e instanceof Error ? e.message : 'Something went wrong') }
  }

  if (!user) return <AuthScreen onAuthenticated={u => { setUser(u); refresh() }} />

  return (
    <div className="app">
      <header>
        <div><h1>SokoLink</h1><p>Moving produce to buyers before the shelf-life clock runs out.</p></div>
        <div className="account"><span>{user.name} · {user.role}</span><button className="quiet" onClick={() => { clearSession(); setUser(null) }}>Sign out</button></div>
        <nav aria-label="Sections">
          {TABS.filter(([id]) => id !== 'settlements' || user.role === 'admin').map(([id, label]) => <button key={id} className={tab === id ? 'tab on' : 'tab'} aria-current={tab === id} onClick={() => setTab(id)}>{label}</button>)}
        </nav>
      </header>
      {error && <div className="banner" role="alert">Cannot reach the API ({error}). Retrying every few seconds.</div>}
      <div className={toast ? (toast.bad ? 'toast bad' : 'toast') : 'toast hidden'} role="status" aria-live="polite">{toast?.text}</div>
      {tab === 'board' && <main><StatsStrip stats={board.stats} /><div className="grid">
        <LotsPanel lots={board.lots} onStore={id => run(() => api.coldStore(id), 'Lot moved to a cold room.')} />
        <MatchesPanel matches={board.matches} onAction={(id, action) => run(() => api.matchAction(id, action), result => {
          const data = result as { status?: string; payout_status?: string }
          if (action === 'accept' && data.status === 'awaiting_payment') return 'STK Push sent to the buyer. Waiting for M-Pesa confirmation.'
          if (action === 'deliver' && data.payout_status === 'payout_pending') return 'Delivery confirmed. Payout is pending manual settlement.'
          if (action === 'decline') return 'Match cancelled. Any required refund is tracked for settlement.'
          return { accept: 'Accepted. Payment is held in escrow.', pickup: 'Marked as picked up.', deliver: 'Delivery confirmed and payment released.', decline: 'Match cancelled.' }[action]
        })} />
        <ActivityPanel events={board.events} />
      </div></main>}
      {tab === 'lot' && <main className="narrow"><ListLotForm crops={board.crops} onDone={ok} onError={bad} /></main>}
      {tab === 'order' && <main className="narrow"><PostOrderForm crops={board.crops} onDone={ok} onError={bad} /></main>}
      {tab === 'fleet' && <main><Fleet transporters={board.transporters} warehouses={board.warehouses} onDone={ok} onError={bad} /></main>}
      {tab === 'settlements' && user.role === 'admin' && <SettlementsPanel />}
    </div>
  )
}
