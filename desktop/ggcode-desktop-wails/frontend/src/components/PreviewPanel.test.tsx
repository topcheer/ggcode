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
vi.mock('../../wailsjs/go/main/App', () => ({
  PreviewAttach: (...a: unknown[]) => attach(...a),
  PreviewDetach: (...a: unknown[]) => detach(...a),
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
  beforeEach(() => { listeners.clear(); attach.mockClear(); detach.mockClear(); localStorage.clear() })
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
