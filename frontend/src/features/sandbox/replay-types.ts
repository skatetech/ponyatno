import type { Point } from './engine'
export type Place = { name: string; point: Point; demand: number }
export type ReplayOrder = { id: number; from: number; to: number; price: number; distance: number; duration: number }
export type ReplayEvent = {
  at: number; kind: 'feed' | 'smart'; driverId: number; zone: number | null; radius: number
  ids: number[]; pickup: number[]
}
export type Replay = {
  version: 1; shiftId: number; driverId: number; start: string; duration: number
  places: Place[]; orders: ReplayOrder[]; events: ReplayEvent[]
}
export type ReplayCatalog = { shifts: { id: number; driverId: number; start: string; duration: number; file: string }[] }
