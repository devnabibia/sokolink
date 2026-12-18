export const kg = (n: number) => `${Math.round(n).toLocaleString('en-KE')} kg`
export const kes = (n: number) => `KES ${Math.round(n).toLocaleString('en-KE')}`

export function hoursLabel(h: number): string {
  if (h < 1) return `${Math.max(1, Math.round(h * 60))} min left`
  if (h < 48) return `${Math.round(h)} h left`
  return `${Math.round(h / 24)} days left`
}

export function ago(iso: string): string {
  const s = Math.max(0, (Date.now() - new Date(iso).getTime()) / 1000)
  if (s < 60) return 'just now'
  if (s < 3600) return `${Math.floor(s / 60)} min ago`
  if (s < 86400) return `${Math.floor(s / 3600)} h ago`
  return `${Math.floor(s / 86400)} d ago`
}
