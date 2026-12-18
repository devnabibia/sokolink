import { useState } from 'react'
import { api } from '../api'
import { kg } from '../format'
import { HUBS, type Transporter, type Warehouse } from '../types'

interface Props {
  transporters: Transporter[]; warehouses: Warehouse[]
  onDone: (message: string) => void; onError: (message: string) => void
}

export function Fleet({ transporters, warehouses, onDone, onError }: Props) {
  const [name, setName] = useState('')
  const [phone, setPhone] = useState('')
  const [vehicle, setVehicle] = useState('Pickup')
  const [cap, setCap] = useState('')
  const [hub, setHub] = useState(0)

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    try {
      await api.createTransporter({
        name, phone, vehicle, capacity_kg: Number(cap), lat: HUBS[hub].lat, lng: HUBS[hub].lng,
      })
      onDone(`${name} added to the fleet.`)
      setName(''); setPhone(''); setCap('')
    } catch (err) {
      onError(err instanceof Error ? err.message : 'Could not add vehicle')
    }
  }

  return (
    <div className="fleet">
      <section>
        <h2>Vehicles</h2>
        <ul className="rows">
          {transporters.map((t) => (
            <li key={t.id}>
              <div className="line">
                <strong>{t.name}</strong>
                <span>{t.vehicle}, {kg(t.capacity_kg)}</span>
                <span className={`chip ${t.available ? 'ok' : ''}`}>{t.available ? 'Free' : 'On a job'}</span>
              </div>
              <div className="line sub"><span>{t.phone}</span></div>
            </li>
          ))}
        </ul>
        <form className="form inline" onSubmit={submit}>
          <h3>Add a vehicle</h3>
          <label className="field">Driver or company
            <input value={name} onChange={(e) => setName(e.target.value)} required />
          </label>
          <label className="field">Phone number
            <input value={phone} onChange={(e) => setPhone(e.target.value)} required />
          </label>
          <label className="field">Vehicle type
            <select value={vehicle} onChange={(e) => setVehicle(e.target.value)}>
              {['Pickup', 'Canter', 'Lorry', 'Refrigerated'].map((v) => (<option key={v}>{v}</option>))}
            </select>
          </label>
          <label className="field">Capacity in kg
            <input type="number" min="1" value={cap} onChange={(e) => setCap(e.target.value)} required />
          </label>
          <label className="field">Based in
            <select value={hub} onChange={(e) => setHub(Number(e.target.value))}>
              {HUBS.map((h, i) => (<option key={h.name} value={i}>{h.name}</option>))}
            </select>
          </label>
          <button>Add vehicle</button>
        </form>
      </section>

      <section>
        <h2>Storage</h2>
        <ul className="rows">
          {warehouses.map((w) => (
            <li key={w.id}>
              <div className="line">
                <strong>{w.name}</strong>
                <span>{kg(w.reserved_kg)} of {kg(w.capacity_kg)} reserved</span>
                <span className={`chip ${w.cold ? 'cold' : ''}`}>{w.cold ? 'Cold room' : 'Dry store'}</span>
              </div>
              <div className="shelf fresh" role="img" aria-label="Capacity reserved">
                <span style={{ width: `${(w.reserved_kg / w.capacity_kg) * 100}%` }} />
              </div>
            </li>
          ))}
        </ul>
      </section>
    </div>
  )
}
