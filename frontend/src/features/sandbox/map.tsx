import { useEffect, useRef, useState } from 'react'
import { Crosshair, Layers, MapPin, Minus, Plus, RotateCcw } from 'lucide-react'
import { CENTER, PLACES, type Driver, type Order, type Point } from './engine'

type Disposable = { destroy(): void }
type MapInstance = Disposable & {
  on(type: string, callback: (event: { error?: { message?: string }; type?: string }) => void): void
  setCenter(center: Point, options?: { duration: number }): void
  getZoom(): number; setZoom(zoom: number): void
}
type Marker = Disposable & { setCoordinates(coordinates: Point): void; getContent(): HTMLElement }
type SDK = {
  Map: new (container: HTMLElement, options: { center: Point; zoom: number; key: string; zoomControl: boolean; pitch: number }) => MapInstance
  HtmlMarker: new (map: MapInstance, options: { coordinates: Point; html: HTMLElement; anchor: number[] }) => Marker
  Polyline: new (map: MapInstance, options: { coordinates: Point[]; color: string; width: number }) => Disposable
  Circle: new (map: MapInstance, options: { coordinates: Point; radius: number; color: string; strokeColor: string; strokeWidth: number }) => Disposable
}
declare global { interface Window { mapgl?: SDK } }
let loading: Promise<SDK> | undefined
function loadMap(): Promise<SDK> {
  if (window.mapgl) return Promise.resolve(window.mapgl)
  if (loading) return loading
  loading = new Promise<SDK>((resolve, reject) => {
    const script = document.createElement('script')
    script.src = 'https://mapgl.2gis.com/api/js/v1'
    script.async = true
    const timeout = window.setTimeout(() => { script.remove(); loading = undefined; reject(new Error('2ГИС не ответил. Проверьте подключение к интернету.')) }, 15000)
    script.onload = () => {
      window.clearTimeout(timeout)
      if (window.mapgl) resolve(window.mapgl)
      else { loading = undefined; reject(new Error('Не удалось загрузить API карты 2ГИС.')) }
    }
    script.onerror = () => { window.clearTimeout(timeout); loading = undefined; script.remove(); reject(new Error('Не удалось подключиться к 2ГИС. Проверьте сеть и разрешённые домены.')) }
    document.head.appendChild(script)
  })
  return loading
}
const carSvg = '<svg viewBox="0 0 24 24" width="23" height="23" fill="none" stroke="currentColor" stroke-width="1.8"><path d="m5 10 2-6h10l2 6M5 10h14v8H5zM3 10h2m14 0h2M7 18v3m10-3v3M7 13h2m6 0h2"/></svg>'
type Props = { drivers: Driver[]; orders: Order[]; selected: number | null; now: number; onSelect(id: number): void }
export function CityMap({ drivers, orders, selected, now, onSelect }: Props) {
  const container = useRef<HTMLDivElement>(null)
  const instance = useRef<MapInstance | null>(null)
  const sdk = useRef<SDK | null>(null)
  const markers = useRef<Map<number, Marker>>(new Map())
  const onSelectRef = useRef(onSelect)
  const [status, setStatus] = useState<'loading' | 'ready' | 'error'>('loading')
  const [error, setError] = useState('')
  const [attempt, setAttempt] = useState(0)
  const [zones, setZones] = useState(true)
  useEffect(() => { onSelectRef.current = onSelect }, [onSelect])
  useEffect(() => {
    let disposed = false
    let map: MapInstance | undefined
    let timer: number | undefined
    const ownedMarkers = markers.current
    setStatus('loading')
    const key = import.meta.env.VITE_2GIS_API_KEY as string | undefined
    if (!key) { setError('Добавьте VITE_2GIS_API_KEY в frontend/.env.local и перезапустите фронтенд.'); setStatus('error'); return }
    void loadMap().then(api => {
      if (disposed || !container.current) return
      sdk.current = api
      map = new api.Map(container.current, { center: CENTER, zoom: 12.5, key, zoomControl: false, pitch: 0 })
      instance.current = map
      timer = window.setTimeout(() => {
        if (!disposed) { setError('Карта не загрузилась. Проверьте доступ ключа к Map Tiles API и ограничения домена в кабинете 2ГИС.'); setStatus('error') }
      }, 20000)
      map.on('load', () => { window.clearTimeout(timer); if (!disposed) setStatus('ready') })
      map.on('error', e => {
        if (disposed) return
        window.clearTimeout(timer)
        setError(e.error?.message ?? '2ГИС вернул ошибку. Проверьте ключ, доступ к Map Tiles API и подключение к сети.')
        setStatus('error')
      })
    }).catch((e: unknown) => { if (!disposed) { setError(e instanceof Error ? e.message : 'Ошибка подключения карты'); setStatus('error') } })
    return () => {
      disposed = true; window.clearTimeout(timer)
      ownedMarkers.forEach(marker => marker.destroy()); ownedMarkers.clear()
      map?.destroy(); instance.current = null
    }
  }, [attempt])
  useEffect(() => {
    const map = instance.current, api = sdk.current
    if (!map || !api || status !== 'ready') return
    const currentIds = new Set(drivers.map(d => d.id))
    markers.current.forEach((marker, id) => { if (!currentIds.has(id)) { marker.destroy(); markers.current.delete(id) } })
    for (const d of drivers) {
      let marker = markers.current.get(d.id)
      if (!marker) {
        const button = document.createElement('button')
        button.type = 'button'
        button.innerHTML = carSvg
        button.addEventListener('click', () => onSelectRef.current(d.id))
        marker = new api.HtmlMarker(map, { coordinates: d.position, html: button, anchor: [22, 22] })
        markers.current.set(d.id, marker)
      }
      const button = marker.getContent().querySelector('button')!
      button.className = `car-marker ${selected === d.id ? 'selected' : ''} ${d.status === 'offline' ? 'offline' : ''}`
      button.style.setProperty('--driver-color', d.color)
      button.setAttribute('aria-label', `Выбрать водителя ${d.name}`)
      button.title = d.name
      marker.setCoordinates(d.position)
    }
  }, [drivers, selected, status])
  useEffect(() => {
    const map = instance.current, api = sdk.current
    if (!map || !api || status !== 'ready') return
    const objects: Disposable[] = []
    for (const o of orders.filter(o => o.status === 'waiting' && o.expires > now)) {
      const element = document.createElement('div')
      element.className = 'order-marker'
      element.textContent = `${o.price} ₽`
      element.title = `Заказ №${o.id} · ${PLACES[o.from].name}`
      objects.push(new api.HtmlMarker(map, { coordinates: PLACES[o.from].point, html: element, anchor: [25, 32] }))
    }
    const driver = drivers.find(d => d.id === selected)
    const order = orders.find(o => o.id === driver?.activeOrder)
    if (driver && order) {
      objects.push(new api.Polyline(map, { coordinates: [driver.position, ...(driver.status === 'pickup' ? [PLACES[order.from].point] : []), PLACES[order.to].point], color: driver.color, width: 5 }))
    }
    return () => objects.forEach(object => object.destroy())
  }, [orders, drivers, selected, now, status])
  useEffect(() => {
    const map = instance.current, api = sdk.current
    if (!map || !api || status !== 'ready' || !zones) return
    const objects = PLACES.map(place => new api.Circle(map, { coordinates: place.point, radius: 350 + place.demand * 150, color: '#a3d85820', strokeColor: '#85b64a55', strokeWidth: 1 }))
    return () => objects.forEach(object => object.destroy())
  }, [zones, status])
  const focus = () => {
    const d = drivers.find(d => d.id === selected)
    instance.current?.setCenter(d?.position ?? CENTER, { duration: 400 })
    instance.current?.setZoom(13)
  }
  return <section className="city-map" aria-label="Карта симуляции Якутска">
    <div ref={container} className="map-canvas" data-testid="map-canvas" />
    {status !== 'ready' && <div className="map-placeholder">
      <div className="map-placeholder-grid" />
      <div className="map-message" role={status === 'error' ? 'alert' : 'status'}>
        <MapPin size={28} />
        <h3>{status === 'loading' ? 'Открываем Якутск' : 'Карта временно недоступна'}</h3>
        <p>{status === 'loading' ? 'Подключаем карту 2ГИС. Симулятор уже готов к работе.' : error}</p>
        {status === 'error' && <button className="button" onClick={() => setAttempt(n => n + 1)}><RotateCcw size={16} />Повторить</button>}
      </div>
    </div>}
    <div className="map-location"><MapPin size={16} /><strong>Якутск</strong><span>Республика Саха</span></div>
    <div className="map-controls">
      <button aria-label="Приблизить карту" disabled={status !== 'ready'} onClick={() => instance.current?.setZoom(instance.current.getZoom() + 1)}><Plus size={19} /></button>
      <button aria-label="Отдалить карту" disabled={status !== 'ready'} onClick={() => instance.current?.setZoom(instance.current.getZoom() - 1)}><Minus size={19} /></button>
      <button aria-label="Показать выбранного водителя" disabled={status !== 'ready'} onClick={focus}><Crosshair size={19} /></button>
      <button aria-label="Показать зоны спроса" aria-pressed={zones} onClick={() => setZones(v => !v)}><Layers size={19} /></button>
    </div>
    <div className="map-legend"><span><i className="legend-driver" />Водители</span><span><i className="legend-order" />Заказы</span>{zones && <span><i className="legend-zone" />Демо-зоны спроса</span>}</div>
    <div className="map-note">Маршруты и движение схематические</div>
  </section>
}
