export type Point = [number, number]
export const PLACES: { name: string; point: Point; demand: number }[] = [
  { name: 'Площадь Ленина', point: [129.7331, 62.0272], demand: 1.6 },
  { name: 'Старый город', point: [129.7455, 62.0291], demand: 1.3 },
  { name: 'ТРК «Туймаада»', point: [129.7206, 62.0356], demand: 1.8 },
  { name: 'СВФУ', point: [129.7142, 62.0167], demand: 1.1 },
  { name: 'Крестьянский рынок', point: [129.7025, 62.0443], demand: 1.4 },
  { name: 'Аэропорт', point: [129.7544, 62.0866], demand: 2.1 },
  { name: '203-й микрорайон', point: [129.7605, 62.0484], demand: 1.5 },
  { name: 'Площадь Орджоникидзе', point: [129.7243, 62.024], demand: 1.2 },
]
export const CENTER: Point = [129.7305, 62.038]
export const COLORS = ['#3881ed', '#9b61d5', '#ec9550', '#cf5579', '#16a394', '#6975d4']
export type DriverStatus = 'idle' | 'pickup' | 'trip' | 'offline'
export type Driver = {
  id: number; name: string; car: string; color: string; position: Point; home: number
  status: DriverStatus; auto: boolean; minPrice: number; radius: number
  earnings: number; rides: number; distance: number; activeOrder: number | null
  legStart: Point; legAt: number; legDuration: number; skipped: number[]
}
export type Order = {
  id: number; from: number; to: number; price: number; created: number; expires: number
  status: 'waiting' | 'pickup' | 'trip' | 'done' | 'expired'
  driverId: number | null; bid: number | null; smart: boolean
}
export type SimEvent = { id: number; at: number; type: 'order' | 'bid' | 'ride' | 'system' | 'assistant'; text: string; driverId?: number }
export type LogEntry = { ts: string; speaker: 'assistant' | 'driver'; order_id: number | ''; action: 'announce' | 'recommend' | 'info' | 'command'; bid: number | ''; text: string; real_ts: string }
export type Simulation = {
  now: number; running: boolean; speed: number; demand: number; drivers: Driver[]; orders: Order[]
  events: SimEvent[]; logs: LogEntry[]; selected: number | null; nextDriver: number; nextOrder: number
  nextEvent: number; nextSpawn: number; seed: number; startedAt: number
}
export type Action =
  | { type: 'tick'; realAt: number }
  | { type: 'running'; value: boolean }
  | { type: 'speed'; value: number }
  | { type: 'demand'; value: number }
  | { type: 'select'; id: number }
  | { type: 'add'; name: string; car: string; zone: number; minPrice: number; radius: number }
  | { type: 'remove'; id: number }
  | { type: 'toggleAuto'; id: number }
  | { type: 'toggleOnline'; id: number }
  | { type: 'spawn'; realAt: number }
  | { type: 'bid'; driverId: number; orderId: number; price: number; realAt: number }
  | { type: 'skip'; driverId: number; orderId: number; realAt: number }
  | { type: 'reset'; realAt: number }

export function km(a: Point, b: Point) {
  const rad = Math.PI / 180
  const lat = (b[1] - a[1]) * rad, lon = (b[0] - a[0]) * rad
  const h = Math.sin(lat / 2) ** 2 + Math.cos(a[1] * rad) * Math.cos(b[1] * rad) * Math.sin(lon / 2) ** 2
  return 6371 * 2 * Math.atan2(Math.sqrt(h), Math.sqrt(1 - h))
}
export function clock(seconds: number) {
  return new Date(Date.UTC(2026, 10, 28, 18) + seconds * 1000).toISOString().slice(11, 19)
}
export function money(value: number) { return `${Math.round(value).toLocaleString('ru-RU')} ₽` }
export function tripKm(order: Order) { return km(PLACES[order.from].point, PLACES[order.to].point) * 1.3 }
export function recommendedBid(order: Order) { return Math.max(order.price, Math.round(tripKm(order) * 70 / 10) * 10) }
export function feedFor(state: Simulation, driver: Driver) {
  if (driver.status !== 'idle') return []
  return state.orders.filter(o => o.status === 'waiting' && o.expires > state.now && o.price >= driver.minPrice && !driver.skipped.includes(o.id) && km(driver.position, PLACES[o.from].point) <= driver.radius)
    .sort((a, b) => (b.price / (tripKm(b) + km(driver.position, PLACES[b.from].point) + 1)) - (a.price / (tripKm(a) + km(driver.position, PLACES[a.from].point) + 1)))
}
function driver(id: number, name: string, car: string, home: number): Driver {
  const position = [...PLACES[home].point] as Point
  return { id, name, car, home, position, color: COLORS[(id - 1) % COLORS.length], status: 'idle', auto: false, minPrice: 200, radius: 5, earnings: 0, rides: 0, distance: 0, activeOrder: null, legStart: position, legAt: 0, legDuration: 0, skipped: [] }
}
function event(s: Simulation, type: SimEvent['type'], text: string, driverId?: number) {
  s.events.unshift({ id: s.nextEvent++, at: s.now, type, text, driverId })
  s.events = s.events.slice(0, 150)
}
function log(s: Simulation, speaker: LogEntry['speaker'], action: LogEntry['action'], text: string, realAt: number, order_id: number | '' = '', bid: number | '' = '') {
  s.logs.push({ ts: `2026-11-28 ${clock(s.now)}`, speaker, action, order_id, bid, text, real_ts: new Date(realAt).toISOString() })
}
function random(s: Simulation) {
  s.seed = (Math.imul(s.seed, 1664525) + 1013904223) >>> 0
  return s.seed / 4294967296
}
function spawn(s: Simulation, realAt: number) {
  const from = Math.floor(random(s) * PLACES.length)
  const to = (from + 1 + Math.floor(random(s) * (PLACES.length - 1))) % PLACES.length
  const price = Math.round((200 + km(PLACES[from].point, PLACES[to].point) * 80 + random(s) * 150) / 10) * 10
  const order: Order = { id: s.nextOrder++, from, to, price, created: s.now, expires: s.now + 120, status: 'waiting', driverId: null, bid: null, smart: random(s) > .4 }
  s.orders.push(order)
  event(s, 'order', `Заказ №${order.id}: ${PLACES[from].name} · ${money(price)}`)
  for (const d of s.drivers) {
    if (!feedFor(s, d).some(o => o.id === order.id)) continue
    const text = `${d.name}: ${PLACES[from].name} → ${PLACES[to].name}, ${money(price)}, подача ${km(d.position, PLACES[from].point).toFixed(1)} км. Ставка ${money(recommendedBid(order))}.`
    log(s, 'assistant', 'recommend', text, realAt, order.id, recommendedBid(order))
    event(s, 'assistant', text, d.id)
  }
}
export function initialState(realAt = Date.now()): Simulation {
  const s: Simulation = { now: 0, running: false, speed: 10, demand: 1, drivers: [driver(1, 'Александр Петров', 'Toyota Camry · А 124 АА', 0), driver(2, 'Мария Иванова', 'Hyundai Solaris · М 518 КК', 2), driver(3, 'Дмитрий Попов', 'Kia Rio · В 703 ОО', 4)], orders: [], events: [], logs: [], selected: 1, nextDriver: 4, nextOrder: 1001, nextEvent: 1, nextSpawn: 30, seed: 42, startedAt: realAt }
  event(s, 'system', 'Песочница готова. Запустите смену или создайте заказ вручную.')
  for (let i = 0; i < 3; i++) spawn(s, realAt)
  return s
}
function accept(s: Simulation, d: Driver, o: Order, price: number, realAt: number, automatic = false) {
  if (d.status !== 'idle' || o.status !== 'waiting' || o.expires <= s.now || !feedFor(s, d).some(x => x.id === o.id) || !Number.isFinite(price) || price < o.price || price > o.price * 2) return
  log(s, 'driver', 'command', `${automatic ? 'Автопилот: ' : ''}Ставь ${price} рублей`, realAt, o.id, price)
  event(s, 'bid', `${d.name} предложил ${money(price)} за заказ №${o.id}`, d.id)
  // The sandbox passenger rejects excessive bids; no historical outcomes are used.
  if (price > o.price * 1.35) {
    d.skipped.push(o.id)
    event(s, 'system', `Пассажир отклонил ставку на заказ №${o.id}`, d.id)
    return
  }
  o.driverId = d.id; o.bid = price; o.status = 'pickup'
  d.activeOrder = o.id; d.status = 'pickup'; d.legStart = [...d.position]; d.legAt = s.now
  d.legDuration = Math.max(15, km(d.position, PLACES[o.from].point) / 30 * 3600)
  event(s, 'ride', `${d.name} едет на подачу · заказ №${o.id}`, d.id)
}
function advance(s: Simulation, realAt: number) {
  s.now += 1
  for (const o of s.orders) {
    if (o.status === 'waiting' && o.expires <= s.now) {
      o.status = 'expired'
      event(s, 'system', `У заказа №${o.id} истекло время ожидания`)
    }
  }
  for (const d of s.drivers) {
    const o = s.orders.find(x => x.id === d.activeOrder)
    if (!o || (d.status !== 'pickup' && d.status !== 'trip')) continue
    const target = PLACES[d.status === 'pickup' ? o.from : o.to].point
    const progress = Math.min(1, (s.now - d.legAt) / d.legDuration)
    const previous = d.position
    d.position = [d.legStart[0] + (target[0] - d.legStart[0]) * progress, d.legStart[1] + (target[1] - d.legStart[1]) * progress]
    d.distance += km(previous, d.position)
    if (progress < 1) continue
    if (d.status === 'pickup') {
      d.status = 'trip'; o.status = 'trip'; d.legAt = s.now; d.legStart = [...d.position]
      d.legDuration = Math.max(30, tripKm(o) / 35 * 3600)
      event(s, 'ride', `${d.name}: пассажир в машине, едем в ${PLACES[o.to].name}`, d.id)
    } else {
      d.status = 'idle'; d.activeOrder = null; d.earnings += o.bid ?? o.price; d.rides += 1; o.status = 'done'
      event(s, 'ride', `${d.name} завершил заказ №${o.id} · +${money(o.bid ?? o.price)}`, d.id)
      log(s, 'assistant', 'info', `Поездка завершена. За смену ${d.rides} поездок, ${money(d.earnings)}.`, realAt, o.id)
    }
  }
  if (s.now >= s.nextSpawn) {
    spawn(s, realAt)
    s.nextSpawn = s.now + Math.round(30 / s.demand)
  }
  for (const d of s.drivers) {
    if (!d.auto || d.status !== 'idle') continue
    const best = feedFor(s, d)[0]
    if (best && s.now - best.created >= 5) accept(s, d, best, recommendedBid(best), realAt, true)
  }
  // Keep long-running sessions bounded, retaining active and recent orders.
  if (s.orders.length > 400) s.orders = s.orders.filter(o => o.status === 'waiting' || o.status === 'pickup' || o.status === 'trip' || o.id > s.nextOrder - 200)
}
export function reducer(state: Simulation, action: Action): Simulation {
  if (action.type === 'reset') return initialState(action.realAt)
  if (action.type === 'tick' && !state.running) return state
  const s = structuredClone(state)
  const d = 'id' in action ? s.drivers.find(x => x.id === action.id) : undefined
  switch (action.type) {
    case 'tick': for (let i = 0; i < s.speed; i++) advance(s, action.realAt); break
    case 'running': s.running = action.value; break
    case 'speed': if ([1, 5, 10, 30, 60].includes(action.value)) s.speed = action.value; break
    case 'demand': if ([.5, 1, 2, 3].includes(action.value)) { s.demand = action.value; s.nextSpawn = s.now + Math.round(30 / s.demand) }; break
    case 'select': if (d) s.selected = d.id; break
    case 'spawn': spawn(s, action.realAt); break
    case 'add': {
      if (!action.name.trim() || action.name.trim().length > 60 || !action.car.trim() || action.car.trim().length > 80 || !PLACES[action.zone] || !Number.isFinite(action.minPrice) || action.minPrice < 0 || action.minPrice > 10000 || !Number.isFinite(action.radius) || action.radius < 1 || action.radius > 20 || s.drivers.length >= 30) return state
      const added = driver(s.nextDriver++, action.name.trim(), action.car.trim(), action.zone)
      added.minPrice = action.minPrice; added.radius = action.radius
      s.drivers.push(added); s.selected = added.id
      event(s, 'system', `${added.name} вышел на линию`, added.id)
      break
    }
    case 'remove':
      if (d && (d.status === 'idle' || d.status === 'offline')) {
        s.drivers = s.drivers.filter(x => x.id !== d.id)
        if (s.selected === d.id) s.selected = s.drivers[0]?.id ?? null
        event(s, 'system', `${d.name} удалён из песочницы`)
      }
      break
    case 'toggleAuto': if (d) d.auto = !d.auto; break
    case 'toggleOnline': if (d && (d.status === 'idle' || d.status === 'offline')) d.status = d.status === 'offline' ? 'idle' : 'offline'; break
    case 'bid': {
      const bidder = s.drivers.find(x => x.id === action.driverId), order = s.orders.find(x => x.id === action.orderId)
      if (bidder && order) accept(s, bidder, order, action.price, action.realAt)
      break
    }
    case 'skip': {
      const skipper = s.drivers.find(x => x.id === action.driverId)
      if (skipper && feedFor(s, skipper).some(o => o.id === action.orderId)) {
        skipper.skipped.push(action.orderId)
        log(s, 'driver', 'command', 'Пропусти', action.realAt, action.orderId)
        event(s, 'system', `${skipper.name} пропустил заказ №${action.orderId}`, skipper.id)
      }
      break
    }
  }
  return s
}
export function exportLog(entries: LogEntry[]) {
  const keys: (keyof LogEntry)[] = ['ts', 'speaker', 'order_id', 'action', 'bid', 'text', 'real_ts']
  // Spreadsheet applications interpret leading formula characters even in quoted CSV cells.
  const cell = (value: string | number) => `"${String(value).replace(/^[=+@-]/, "'$&").replaceAll('"', '""')}"`
  return '\uFEFF' + [keys.join(','), ...entries.map(e => keys.map(k => cell(e[k])).join(','))].join('\r\n')
}
