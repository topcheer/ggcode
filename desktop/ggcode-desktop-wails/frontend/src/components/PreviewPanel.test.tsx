// @vitest-environment jsdom
// Preview panel integration contract (docs/design/desktop-preview-panel.md):
// event wiring (preview:candidate / preview:state / chat:stream), attach /
// detach on mode changes, dismissed-port memory, and the pin-Live escape
// hatch. Wails bindings and runtime events are mocked.
import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, cleanup, act, fireEvent } from '@testing-library/react'

type Listener = (ev: unknown) => void
const listeners = new Map<string, Set<Listener>>()
const emit = (name: string, ev: unknown) => {
  for (const l of listeners.get(name) || []) l(ev)
}

vi.mock('../../wailsjs/runtime/runtime', () => ({
  EventsOn: (name: string, cb: Listener) => {
    if (!listeners.has(name)) listeners.set(name, new Set())
    listeners.get(name)!.add(cb)
    return () => listeners.get(name)?.delete(cb)
  },
  EventsOff: (name: string) => listeners.delete(name),
  BrowserOpenURL: vi.fn(),
}))

const attach = vi.fn().mockResolvedValue(undefined)
const detach = vi.fn().mockResolvedValue(undefined)
const setDevice = vi.fn().mockResolvedValue(undefined)
const input = vi.fn().mockResolvedValue(undefined)
vi.mock('../../wailsjs/go/main/App', () => ({
  PreviewAttach: (...a: unknown[]) => attach(...a),
  PreviewDetach: (...a: unknown[]) => detach(...a),
  PreviewSetDevice: (...a: unknown[]) => setDevice(...a),
  PreviewInput: (...a: unknown[]) => input(...a),
  PreviewStreamURL: vi.fn().mockResolvedValue('/__preview/stream?token=t'),
  PreviewProbeURL: vi.fn().mockResolvedValue({ url: '', embeddable: true, statusCode: 200 }),
  PreviewState: vi.fn().mockResolvedValue({ attached: false, active: false, url: '' }),
}))

import { PreviewPanel } from './PreviewPanel'

const flush = async (ms = 0) => { await act(async () => { await new Promise(r => setTimeout(r, ms)) }) }

// Outside an I18n provider t() returns the key itself; with one it may
// resolve to en or zh. Accept all three.
const buttonByTitle = (container: HTMLElement, key: string, en: string, zh: string) => {
  const b = [...container.querySelectorAll('button')].find(el => [key, en, zh].includes(el.title))
  if (!b) throw new Error(`no button titled ${key} / ${en} / ${zh}`)
  return b
}

describe('PreviewPanel', () => {
  beforeEach(() => { listeners.clear(); attach.mockClear(); detach.mockClear(); setDevice.mockClear(); input.mockClear(); localStorage.clear() })
  afterEach(cleanup)

  it('renders nothing until a dev server is detected, then opens Live with that URL', async () => {
    const { container } = render(<PreviewPanel workspace="ws" openSignal={0} />)
    expect(container.firstChild).toBeNull()

    emit('preview:candidate', { url: 'http://localhost:5173', port: 5173, jobId: 'j1', source: 'npm run dev' })
    await flush()

    const input = container.querySelector('input') as HTMLInputElement
    expect(input.value).toBe('http://localhost:5173')
    // probe resolves embeddable -> the iframe is rendered
    await flush()
    const iframe = container.querySelector('iframe') as HTMLIFrameElement
    expect(iframe?.src).toBe('http://localhost:5173/')
    expect(attach).not.toHaveBeenCalled()
  })

  it('follows the agent: a browser tool call switches to Agent mode and attaches the mirror', async () => {
    const { container } = render(<PreviewPanel workspace="ws" openSignal={0} />)
    emit('chat:stream', { type: 'tool_call_done', data: JSON.stringify({ name: 'browser', id: 't1' }) })
    await flush()
    expect(attach).toHaveBeenCalledTimes(1)
    const img = container.querySelector('img') as HTMLImageElement
    expect(img?.getAttribute('src')).toContain('/__preview/stream?token=t')
    // mirror state arrives -> status line says mirroring
    emit('preview:state', { attached: true, active: true, url: 'http://localhost:3000/login' })
    await flush()
    expect(container.textContent).toContain('preview.statusMirroring')
    const input = container.querySelector('input') as HTMLInputElement
    expect(input.value).toBe('http://localhost:3000/login')
    expect(input.readOnly).toBe(true)
  })

  it('pinning Live keeps the user\'s app in front of agent browsing', async () => {
    const { container } = render(<PreviewPanel workspace="ws" openSignal={0} />)
    emit('preview:candidate', { url: 'http://localhost:5173', port: 5173, jobId: 'j1' })
    await flush()
    fireEvent.click(buttonByTitle(container, 'preview.pinLive', 'Pin Live (do not follow the agent)', '固定实时视图（不跟随 agent）'))
    emit('chat:stream', { type: 'tool_call_done', data: JSON.stringify({ name: 'browser', id: 't1' }) })
    await flush()
    expect(attach).not.toHaveBeenCalled()
    expect(container.textContent).toContain('preview.statusPinned')
  })

  it('draws an action marker where the agent is about to click, and switches the viewport preset', async () => {
    const { container } = render(<PreviewPanel workspace="ws" openSignal={0} />)
    emit('chat:stream', { type: 'tool_call_done', data: JSON.stringify({ name: 'browser', id: 't1' }) })
    await flush()
    emit('preview:annotate', { kind: 'click', x: 100, y: 50, vw: 1280, vh: 657, label: '#submit' })
    await flush()
    const marker = [...container.querySelectorAll('div')].find(d => d.textContent?.startsWith('click #submit'))
    expect(marker).toBeTruthy()
    // viewport presets call the Go side with the preset's size
    const phone = [...container.querySelectorAll('button')].find(b => b.textContent === 'preview.device.phone' || b.textContent === 'Phone' || b.textContent === '手机')
    expect(phone).toBeTruthy()
    fireEvent.click(phone!)
    expect(setDevice).toHaveBeenCalledWith(390, 844)
  })

  it('take control forwards pointer events as page coordinates (co-browsing)', async () => {
    const { container } = render(<PreviewPanel workspace="ws" openSignal={0} />)
    emit('chat:stream', { type: 'tool_call_done', data: JSON.stringify({ name: 'browser', id: 't1' }) })
    await flush()
    emit('preview:state', { attached: true, active: true, url: 'http://localhost:3000/', vw: 1280, vh: 657 })
    await flush()
    // jsdom has no layout: force a frame box so the mapping is deterministic
    // (640x328.5 shows a 1280x657 frame at 0.5x with no letterboxing).
    const img = container.querySelector('img') as HTMLImageElement
    Object.defineProperty(img, 'naturalWidth', { value: 1280, configurable: true })
    Object.defineProperty(img, 'naturalHeight', { value: 657, configurable: true })
    img.getBoundingClientRect = () => ({ left: 0, top: 0, width: 640, height: 328.5, right: 640, bottom: 328.5, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect
    fireEvent.load(img)
    const toggle = [...container.querySelectorAll('button')].find(b => b.title === 'preview.control.on' || b.title === 'preview.control.off')!
    fireEvent.click(toggle)
    // nothing is forwarded before the toggle
    expect(input).not.toHaveBeenCalled()
    const overlay = [...container.querySelectorAll('div')].find(d => d.style.cursor === 'crosshair') as HTMLElement
    expect(overlay).toBeTruthy()
    overlay.getBoundingClientRect = () => ({ left: 0, top: 0, width: 640, height: 328.5, right: 640, bottom: 328.5, x: 0, y: 0, toJSON: () => ({}) }) as DOMRect
    fireEvent.pointerDown(overlay, { clientX: 320, clientY: 100, button: 0 })
    fireEvent.pointerUp(overlay, { clientX: 320, clientY: 100, button: 0 })
    fireEvent.wheel(overlay, { clientX: 320, clientY: 100, deltaY: 120 })
    expect(input).toHaveBeenCalledWith('down', 640, 200, 0)
    expect(input).toHaveBeenCalledWith('up', 640, 200, 0)
    expect(input).toHaveBeenCalledWith('wheel', 640, 200, 120)
  })

  it('closing a Live preview remembers the dismissed port and detaches', async () => {
    const { container } = render(<PreviewPanel workspace="ws" openSignal={0} />)
    emit('preview:candidate', { url: 'http://localhost:5173', port: 5173, jobId: 'j1' })
    await flush()
    fireEvent.click(buttonByTitle(container, 'preview.close', 'Close preview', '关闭预览'))
    await flush()
    expect(container.querySelector('input')).toBeNull()
    expect(JSON.parse(localStorage.getItem('ggcode.preview.dismissed.ws') || '[]')).toEqual([5173])
    // the same server does not pop up again
    emit('preview:candidate', { url: 'http://localhost:5173', port: 5173, jobId: 'j2' })
    await flush()
    expect(container.querySelector('input')).toBeNull()
  })
})
