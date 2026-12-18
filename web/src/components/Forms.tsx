import { useState } from 'react'
import { api } from '../api'
import { HUBS, type Crop, type Grade } from '../types'

interface Props { crops: Crop[]; onDone: (message: string) => void; onError: (message: string) => void }

const GRADES: Grade[] = ['A', 'B', 'C']

function GradePicker({ value, onChange, label }: { value: Grade; onChange: (g: Grade) => void; label: string }) {
  return (
    <fieldset className="field">
      <legend>{label}</legend>
      <div className="seg">
        {GRADES.map((g) => (
          <label key={g} className={value === g ? 'on' : ''}>
            <input type="radio" name={label} checked={value === g} onChange={() => onChange(g)} />
            {g}
          </label>
        ))}
      </div>
    </fieldset>
  )
}

export function ListLotForm({ crops, onDone, onError }: Props) {
  const [name, setName] = useState('')
  const [phone, setPhone] = useState('')
  const [crop, setCrop] = useState('')
  const [qty, setQty] = useState('')
  const [grade, setGrade] = useState<Grade>('B')
  const [hub, setHub] = useState(0)
  const [busy, setBusy] = useState(false)

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    try {
      await api.createLot({
        farmer_name: name, farmer_phone: phone, crop: crop || crops[0]?.name,
        quantity_kg: Number(qty), grade, lat: HUBS[hub].lat, lng: HUBS[hub].lng,
      })
      onDone(`Listed ${qty} kg. The matcher will look for a buyer and a vehicle on its next run.`)
      setQty('')
    } catch (err) {
      onError(err instanceof Error ? err.message : 'Could not list produce')
    } finally {
      setBusy(false)
    }
  }

  return (
    <form className="form" onSubmit={submit}>
      <h2>List produce</h2>
      <p className="hint">Farmers can do the same from any phone by dialling the USSD code.</p>
      <label className="field">Farmer name
        <input value={name} onChange={(e) => setName(e.target.value)} required />
      </label>
      <label className="field">Phone number
        <input value={phone} onChange={(e) => setPhone(e.target.value)} placeholder="+254700000000" required />
      </label>
      <label className="field">Crop
        <select value={crop || crops[0]?.name || ''} onChange={(e) => setCrop(e.target.value)}>
          {crops.map((c) => (<option key={c.name}>{c.name}</option>))}
        </select>
      </label>
      <label className="field">Quantity in kg
        <input type="number" min="1" step="any" value={qty} onChange={(e) => setQty(e.target.value)} required />
      </label>
      <GradePicker label="Quality grade" value={grade} onChange={setGrade} />
      <label className="field">Pickup point
        <select value={hub} onChange={(e) => setHub(Number(e.target.value))}>
          {HUBS.map((h, i) => (<option key={h.name} value={i}>{h.name}</option>))}
        </select>
      </label>
      <button disabled={busy}>List produce</button>
    </form>
  )
}

export function PostOrderForm({ crops, onDone, onError }: Props) {
  const [name, setName] = useState('')
  const [phone, setPhone] = useState('')
  const [crop, setCrop] = useState('')
  const [qty, setQty] = useState('')
  const [price, setPrice] = useState('')
  const [grade, setGrade] = useState<Grade>('B')
  const [hours, setHours] = useState('48')
  const [hub, setHub] = useState(0)
  const [busy, setBusy] = useState(false)

  const current = crop || crops[0]?.name || ''
  const ref = crops.find((c) => c.name === current)?.ref_price_kes

  async function submit(e: React.FormEvent) {
    e.preventDefault()
    setBusy(true)
    try {
      await api.createOrder({
        buyer_name: name, buyer_phone: phone, crop: current, quantity_kg: Number(qty),
        max_price_per_kg: Number(price), min_grade: grade, needed_in_hours: Number(hours),
        lat: HUBS[hub].lat, lng: HUBS[hub].lng,
      })
      onDone(`Demand for ${qty} kg ${current} posted.`)
      setQty('')
    } catch (err) {
      onError(err instanceof Error ? err.message : 'Could not post demand')
    } finally {
      setBusy(false)
    }
  }

  return (
    <form className="form" onSubmit={submit}>
      <h2>Post demand</h2>
      <p className="hint">Orders are matched in rolling batches, so posting early gives the matcher more to work with.</p>
      <label className="field">Buyer name
        <input value={name} onChange={(e) => setName(e.target.value)} required />
      </label>
      <label className="field">Phone number
        <input value={phone} onChange={(e) => setPhone(e.target.value)} placeholder="+254722000000" required />
      </label>
      <label className="field">Crop
        <select value={current} onChange={(e) => setCrop(e.target.value)}>
          {crops.map((c) => (<option key={c.name}>{c.name}</option>))}
        </select>
      </label>
      <label className="field">Quantity in kg
        <input type="number" min="1" step="any" value={qty} onChange={(e) => setQty(e.target.value)} required />
      </label>
      <label className="field">Highest price per kg (KES)
        <input type="number" min="1" step="any" value={price} onChange={(e) => setPrice(e.target.value)}
          placeholder={ref ? `Market reference is ${ref}` : ''} required />
      </label>
      <GradePicker label="Lowest grade accepted" value={grade} onChange={setGrade} />
      <label className="field">Needed within (hours)
        <input type="number" min="1" value={hours} onChange={(e) => setHours(e.target.value)} required />
      </label>
      <label className="field">Delivery point
        <select value={hub} onChange={(e) => setHub(Number(e.target.value))}>
          {HUBS.map((h, i) => (<option key={h.name} value={i}>{h.name}</option>))}
        </select>
      </label>
      <button disabled={busy}>Post demand</button>
    </form>
  )
}
