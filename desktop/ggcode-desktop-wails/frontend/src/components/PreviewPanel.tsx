import { useCallback, useEffect, useReducer, useRef, useState } from 'react'
import { Bot, ExternalLink, Globe, MonitorPlay, MousePointerClick, Pin, PinOff, RefreshCw, X } from 'lucide-react'
import { EventsOn, BrowserOpenURL } from '../../wailsjs/runtime/runtime'
import * as App from '../../wailsjs/go/main/App'
import { useTranslation } from '../i18n'
import {
  initialPreviewState, loadAutoPolicy, loadDismissedPorts, mirrorIdleKey, previewPort, previewReducer,
  saveAutoPolicy, saveDismissedPort, type AutoPolicy, type MirrorState, type PreviewCandidate, type PreviewState,
} from './previewState'

// One agent action marker on the mirror (preview:annotate), in page CSS px.
interface ViewMark {
  id: number
  kind: string
  x: number
  y: number
  vw: number
  vh: number
  label?: string
}

// Viewport presets for the mirrored tab (agent mode): the agent's following
// actions see the same width.
const DEVICE_PRESETS = [
  { id: 'desktop', w: 1280, h: 800, key: 'preview.device.desktop' },
  { id: 'tablet', w: 820, h: 1180, key: 'preview.device.tablet' },
  { id: 'phone', w: 390, h: 844, key: 'preview.device.phone' },
] as const

interface PreviewPanelProps {
  workspace: string
  // Increment to open the panel (command palette / shortcuts).
  openSignal: number
}

// Preview panel (docs/design/desktop-preview-panel.md): right-hand panel with
// two modes. Live = the user's dev server in an iframe; Agent = a live mirror
// of the tab the agent's browser tool drives (MJPEG stream). Opens itself on
// `preview:candidate` (dev server detected behind a start_command job) under
// the smart default, and follows every `browser` tool call unless Live is
// pinned. Renders nothing while closed and nothing is pending.
export function PreviewPanel({ workspace, openSignal }: PreviewPanelProps) {
  const { t } = useTranslation()
  const [state, dispatch] = useReducer(previewReducer, initialPreviewState)
  const [policy, setPolicy] = useState<AutoPolicy>(() => loadAutoPolicy())
  const [probe, setProbe] = useState<{ url: string; status: 'checking' | 'ok' | 'blocked'; reason?: string } | null>(null)
  const [streamUrl, setStreamUrl] = useState('')
  const [pageVisible, setPageVisible] = useState(() => document.visibilityState !== 'hidden')
  const [marks, setMarks] = useState<ViewMark[]>([])
  const [device, setDevice] = useState<string>('desktop')
  // Co-browsing: when on, pointer events on the mirror are forwarded to the
  // agent's tab (opt-in, so watching never accidentally interferes).
  const [control, setControl] = useState(false)
  const lastMoveRef = useRef(0)
  const imgRef = useRef<HTMLImageElement>(null)
  const frameBoxRef = useRef({ left: 0, top: 0, width: 0, height: 0 })
  const [, setFrameTick] = useState(0)
  const markSeq = useRef(0)
  const dismissedRef = useRef<number[]>(loadDismissedPorts(workspace))
  const prevSignal = useRef(openSignal)

  // Workspace switch: reload the dismissed-port memory.
  useEffect(() => { dismissedRef.current = loadDismissedPorts(workspace) }, [workspace])

  // ⌘⇧P / command palette: "Toggle Preview Panel" - a true toggle.
  useEffect(() => {
    if (openSignal !== prevSignal.current) {
      prevSignal.current = openSignal
      dispatch({ type: state.open ? 'close' : 'open' })
    }
  }, [openSignal, state.open])

  // Agent mode <-> browser-tool viewer attachment. The Go side keeps the
  // agent's Chrome alive while the viewer is attached and reaps it three
  // minutes after detach (browser_view.go).
  useEffect(() => {
    if (state.open && state.mode === 'agent') {
      App.PreviewAttach().catch(() => { /* browser tool not ready yet */ })
    } else {
      App.PreviewDetach().catch(() => { /* not attached */ })
    }
  }, [state.open, state.mode])

  // Events: dev-server candidates, mirror state, agent browser tool calls.
  useEffect(() => {
    const offCandidate = EventsOn('preview:candidate', (ev: PreviewCandidate) => {
      if (!ev?.url) return
      dispatch({ type: 'candidate', candidate: ev, policy, dismissed: dismissedRef.current })
    })
    const offState = EventsOn('preview:state', (ev: MirrorState) => {
      if (!ev || typeof ev !== 'object') return
      dispatch({ type: 'mirror', mirror: { attached: !!ev.attached, active: !!ev.active, url: ev.url || '', closed: ev.closed, vw: ev.vw, vh: ev.vh } })
    })
    const offStream = EventsOn('chat:stream', (evt: { type?: string; data?: unknown }) => {
      if (evt?.type !== 'tool_call_done') return
      let name = ''
      try {
        const p = typeof evt.data === 'string' ? JSON.parse(evt.data) : evt.data
        name = (p as { name?: string })?.name || ''
      } catch { return }
      if (name === 'browser') dispatch({ type: 'browserToolCall' })
    })
    const offMark = EventsOn('preview:annotate', (ev: Partial<ViewMark>) => {
      if (!ev || typeof ev.x !== 'number' || typeof ev.y !== 'number' || !(ev.vw! > 0)) return
      const id = ++markSeq.current
      const mark: ViewMark = { id, kind: ev.kind || 'click', x: ev.x, y: ev.y, vw: ev.vw || 1, vh: ev.vh || 1, label: ev.label }
      setMarks(prev => [...prev.slice(-5), mark])
      setTimeout(() => setMarks(prev => prev.filter(m => m.id !== id)), 1500)
    })
    // Cancel only OUR subscriptions: EventsOff(name) would drop every
    // listener for that event, including ChatView's own chat:stream
    // listener (ChatView stays mounted, hidden, when the view changes).
    return () => { offCandidate?.(); offState?.(); offStream?.(); offMark?.() }
  }, [policy])

  // Pause the MJPEG <img> while the window is hidden: the Go handler stops
  // streaming when the request context ends, so no frames are produced
  // for a panel nobody can see.
  useEffect(() => {
    const onVis = () => setPageVisible(document.visibilityState !== 'hidden')
    document.addEventListener('visibilitychange', onVis)
    return () => document.removeEventListener('visibilitychange', onVis)
  }, [])

  // Same-origin stream URL (process token), fetched once.
  useEffect(() => {
    if (streamUrl) return
    App.PreviewStreamURL().then(setStreamUrl).catch(() => { /* retry on next mount */ })
  }, [streamUrl])

  // Before rendering an iframe, check the page allows framing.
  useEffect(() => {
    if (!state.liveUrl || state.mode !== 'live') { setProbe(null); return }
    const url = state.liveUrl
    setProbe({ url, status: 'checking' })
    let cancelled = false
    App.PreviewProbeURL(url).then(res => {
      if (cancelled) return
      if (res?.embeddable) setProbe({ url, status: 'ok' })
      else setProbe({ url, status: 'blocked', reason: res?.reason || '' })
    }).catch(() => { if (!cancelled) setProbe({ url, status: 'ok' }) })
    return () => { cancelled = true }
  }, [state.liveUrl, state.liveKey, state.mode])

  const changePolicy = (p: AutoPolicy) => { setPolicy(p); saveAutoPolicy(p) }

  const close = () => {
    // Closing a Live preview remembers the dismissal for this workspace so
    // the same server does not pop up again; closing an Agent mirror only
    // hides it (the next browser call re-opens it).
    if (state.mode === 'live' && state.liveUrl) saveDismissedPort(workspace, previewPort(state.liveUrl))
    dismissedRef.current = loadDismissedPorts(workspace)
    dispatch({ type: 'close' })
  }

  const openExternal = (url: string) => { if (url) BrowserOpenURL(url) }

  const normalizeUrl = (raw: string) => {
    const s = raw.trim()
    if (!s) return ''
    return /^https?:\/\//i.test(s) ? s : `http://${s}`
  }

  // Markers need the displayed frame box (the <img> letterboxes the JPEG
  // with object-fit: contain); recompute on image load and on resizes.
  const measureFrame = useCallback(() => {
    const img = imgRef.current
    if (!img || !img.naturalWidth) return
    const r = img.getBoundingClientRect()
    const scale = Math.min(r.width / img.naturalWidth, r.height / img.naturalHeight)
    frameBoxRef.current = {
      left: (r.width - img.naturalWidth * scale) / 2,
      top: (r.height - img.naturalHeight * scale) / 2,
      width: img.naturalWidth * scale,
      height: img.naturalHeight * scale,
    }
    setFrameTick(n => n + 1)
  }, [])

  useEffect(() => {
    const ro = typeof ResizeObserver !== 'undefined' ? new ResizeObserver(measureFrame) : null
    if (ro && imgRef.current) ro.observe(imgRef.current)
    window.addEventListener('resize', measureFrame)
    return () => { ro?.disconnect(); window.removeEventListener('resize', measureFrame) }
  }, [state.mode, streamUrl, state.mirror.active, pageVisible, measureFrame])

  const applyDevice = (id: string) => {
    const preset = DEVICE_PRESETS.find(p => p.id === id)
    if (!preset) return
    setDevice(id)
    App.PreviewSetDevice(preset.w, preset.h).catch(() => { /* mirrored tab not up yet */ })
  }

  const markStyle = (m: ViewMark): React.CSSProperties => {
    const box = frameBoxRef.current
    return {
      position: 'absolute',
      left: box.left + (m.x / m.vw) * box.width,
      top: box.top + (m.y / m.vh) * box.height,
      transform: 'translate(-50%, -50%)',
      pointerEvents: 'none',
    }
  }

  // Map a pointer event on the mirror to page CSS pixels of the agent's tab.
  const toPage = (e: React.PointerEvent | React.WheelEvent) => {
    const box = frameBoxRef.current
    const host = (e.currentTarget as HTMLElement).getBoundingClientRect()
    const vw = state.mirror.vw || 1
    const vh = state.mirror.vh || 1
    return {
      x: Math.max(0, Math.min(vw, ((e.clientX - host.left - box.left) / box.width) * vw)),
      y: Math.max(0, Math.min(vh, ((e.clientY - host.top - box.top) / box.height) * vh)),
    }
  }
  const send = (kind: string, x: number, y: number, deltaY = 0) => {
    App.PreviewInput(kind, x, y, deltaY).catch(() => { /* mirrored tab not up yet */ })
  }
  const onPointerMove = (e: React.PointerEvent) => {
    if (!control) return
    const now = Date.now()
    if (now - lastMoveRef.current < 40) return
    lastMoveRef.current = now
    const p = toPage(e); send('move', p.x, p.y)
  }
  const onPointerDown = (e: React.PointerEvent) => {
    if (!control) return
    e.preventDefault()
    const p = toPage(e); send('down', p.x, p.y)
  }
  const onPointerUp = (e: React.PointerEvent) => {
    if (!control) return
    const p = toPage(e); send('up', p.x, p.y)
  }
  const onWheel = (e: React.WheelEvent) => {
    if (!control) return
    const p = toPage(e); send('wheel', p.x, p.y, e.deltaY)
  }

  // --- render ---

  // 'ask' policy prompt: a small pill, never steals focus.
  if (!state.open) {
    if (state.promptFor) {
      const c = state.promptFor
      return (
        <div style={{ position: 'absolute', right: 16, bottom: 44, zIndex: 20 }}>
          <div style={{ display: 'flex', alignItems: 'center', gap: 8, padding: '6px 8px 6px 12px', borderRadius: 'var(--radius-lg)', background: 'var(--color-card)', border: '1px solid var(--color-border)', boxShadow: '0 6px 24px rgba(0,0,0,.18)', fontSize: 12 }}>
            <MonitorPlay size={14} style={{ color: 'var(--color-primary)' }} />
            <span style={{ color: 'var(--text-secondary)' }}>{t('preview.prompt', { url: c.url })}</span>
            <button style={btnStyle} onClick={() => dispatch({ type: 'acceptPrompt' })}>{t('preview.open')}</button>
            <button style={iconBtnStyle} title={t('preview.close')} onClick={() => dispatch({ type: 'dismissPrompt' })}><X size={13} /></button>
          </div>
        </div>
      )
    }
    return null
  }

  const showStream = state.mode === 'agent' && pageVisible && !!streamUrl
  const idleKey = mirrorIdleKey(state.mirror.closed)
  const currentUrl = state.mode === 'agent' ? state.mirror.url : state.liveUrl

  return (
    <div style={{
      width: 'min(620px, 48vw)', height: '100%', flexShrink: 0,
      background: 'var(--color-card)', borderLeft: '1px solid var(--color-border)',
      display: 'flex', flexDirection: 'column', minWidth: 320, overflow: 'hidden',
    }}>
      {/* header */}
      <div style={{ display: 'flex', alignItems: 'center', gap: 8, padding: '8px 10px', borderBottom: '1px solid var(--color-border)' }}>
        <MonitorPlay size={15} style={{ color: 'var(--text-secondary)' }} />
        <span style={{ fontSize: 12, fontWeight: 600 }}>{t('preview.title')}</span>
        <div style={{ display: 'flex', marginLeft: 6, borderRadius: 'var(--radius-md)', background: 'var(--color-bg)', padding: 2 }}>
          <button style={{ ...modeBtnStyle, ...(state.mode === 'live' ? modeBtnActive : {}) }} onClick={() => dispatch({ type: 'setMode', mode: 'live' })}>
            <Globe size={12} /> {t('preview.modeLive')}
          </button>
          <button style={{ ...modeBtnStyle, ...(state.mode === 'agent' ? modeBtnActive : {}) }} onClick={() => dispatch({ type: 'setMode', mode: 'agent' })}>
            <Bot size={12} /> {t('preview.modeAgent')}
          </button>
        </div>
        {state.mode === 'agent' && (
          <div style={{ display: 'flex', marginLeft: 6, borderRadius: 'var(--radius-md)', background: 'var(--color-bg)', padding: 2 }} title={t('preview.device.label')}>
            {DEVICE_PRESETS.map(p => (
              <button key={p.id} style={{ ...modeBtnStyle, ...(device === p.id ? modeBtnActive : {}) }} onClick={() => applyDevice(p.id)}>{t(p.key)}</button>
            ))}
          </div>
        )}
        <div style={{ flex: 1 }} />
        {state.mode === 'agent' && (
          <button style={{ ...iconBtnStyle, ...(control ? { color: 'var(--color-primary)', background: 'var(--color-bg)' } : {}) }} title={control ? t('preview.control.off') : t('preview.control.on')} onClick={() => setControl(c => !c)}>
            <MousePointerClick size={13} />
          </button>
        )}
        {state.mode === 'live' && (
          <button style={iconBtnStyle} title={state.pinnedLive ? t('preview.unpinLive') : t('preview.pinLive')} onClick={() => dispatch({ type: 'togglePinLive' })}>
            {state.pinnedLive ? <PinOff size={13} /> : <Pin size={13} />}
          </button>
        )}
        <select value={policy} onChange={e => changePolicy(e.target.value as AutoPolicy)} title={t('preview.policyLabel')}
          style={{ fontSize: 11, background: 'var(--color-bg)', color: 'var(--text-secondary)', border: '1px solid var(--color-border)', borderRadius: 'var(--radius-sm)', padding: '2px 4px' }}>
          <option value="smart">{t('preview.policy.smart')}</option>
          <option value="ask">{t('preview.policy.ask')}</option>
          <option value="never">{t('preview.policy.never')}</option>
        </select>
        <button style={iconBtnStyle} title={t('preview.openExternal')} onClick={() => openExternal(currentUrl)}><ExternalLink size={13} /></button>
        <button style={iconBtnStyle} title={t('preview.close')} onClick={close}><X size={14} /></button>
      </div>

      {/* candidates (one chip per detected server) */}
      {state.candidates.length > 0 && (
        <div style={{ display: 'flex', gap: 6, padding: '6px 10px', borderBottom: '1px solid var(--color-border)', overflowX: 'auto' }}>
          {state.candidates.map(c => {
            const active = state.mode === 'live' && state.liveUrl === c.url
            return (
              <button key={c.port} title={c.source || c.url} onClick={() => dispatch({ type: 'openCandidate', url: c.url })}
                style={{ fontSize: 11, fontFamily: 'var(--font-mono)', whiteSpace: 'nowrap', padding: '3px 8px', borderRadius: 'var(--radius-md)', border: '1px solid var(--color-border)', background: active ? 'var(--color-primary)' : 'var(--color-bg)', color: active ? '#fff' : 'var(--text-secondary)', cursor: 'pointer' }}>
                :{c.port}{c.source ? ` · ${c.source.length > 24 ? c.source.slice(0, 24) + '…' : c.source}` : ''}
              </button>
            )
          })}
        </div>
      )}

      {/* URL bar */}
      <div style={{ display: 'flex', alignItems: 'center', gap: 6, padding: '6px 10px', borderBottom: '1px solid var(--color-border)' }}>
        <input
          key={state.mode + state.liveUrl}
          defaultValue={currentUrl}
          readOnly={state.mode === 'agent'}
          placeholder={t('preview.urlPlaceholder')}
          onKeyDown={e => { if (e.key === 'Enter') { const u = normalizeUrl((e.target as HTMLInputElement).value); if (u) dispatch({ type: 'setLiveUrl', url: u }) } }}
          style={{ flex: 1, fontSize: 11, fontFamily: 'var(--font-mono)', padding: '4px 8px', borderRadius: 'var(--radius-sm)', border: '1px solid var(--color-border)', background: 'var(--color-bg)', color: 'var(--text-primary)', outline: 'none' }}
        />
        {state.mode === 'live' && (
          <button style={iconBtnStyle} title={t('preview.refresh')} onClick={() => dispatch({ type: 'refresh' })}><RefreshCw size={13} /></button>
        )}
      </div>

      {/* body */}
      <div style={{ flex: 1, position: 'relative', background: 'var(--color-bg)', minHeight: 0 }}>
        {state.mode === 'live' && !state.liveUrl && (
          <div style={centerStyle}>{t('preview.empty')}</div>
        )}
        {state.mode === 'live' && state.liveUrl && probe?.status === 'checking' && (
          <div style={centerStyle}>{t('preview.checking')}</div>
        )}
        {state.mode === 'live' && state.liveUrl && probe?.status === 'blocked' && (
          <div style={{ ...centerStyle, padding: 24, textAlign: 'center', gap: 10 }}>
            <div style={{ fontSize: 13, fontWeight: 600 }}>{t('preview.blockedTitle')}</div>
            <div style={{ fontSize: 12, color: 'var(--text-tertiary)', maxWidth: 360 }}>{probe.reason || t('preview.blockedGeneric')}</div>
            <div style={{ fontSize: 12, color: 'var(--text-tertiary)', maxWidth: 360 }}>{t('preview.blockedHint')}</div>
            <button style={btnStyle} onClick={() => openExternal(state.liveUrl)}><ExternalLink size={12} /> {t('preview.openExternal')}</button>
          </div>
        )}
        {state.mode === 'live' && state.liveUrl && probe?.status === 'ok' && (
          <iframe key={`${state.liveUrl}#${state.liveKey}`} src={state.liveUrl} title="preview"
            sandbox="allow-scripts allow-same-origin allow-forms allow-popups allow-modals allow-downloads"
            style={{ width: '100%', height: '100%', border: 0, background: '#fff', display: 'block' }} />
        )}
        {state.mode === 'agent' && (
          <>
            {showStream && <img ref={imgRef} onLoad={measureFrame} src={streamUrl} alt="" draggable={false} style={{ width: '100%', height: '100%', objectFit: 'contain', display: 'block', pointerEvents: 'none', background: '#000' }} />}
            {showStream && control && state.mirror.active && (
              <div
                onPointerMove={onPointerMove} onPointerDown={onPointerDown} onPointerUp={onPointerUp} onWheel={onWheel}
                style={{ position: 'absolute', inset: 0, cursor: 'crosshair', touchAction: 'none' }}
              />
            )}
            {control && (
              <div style={{ position: 'absolute', left: 0, right: 0, top: 0, padding: '4px 10px', fontSize: 11, background: 'rgba(17,24,39,.85)', color: '#e5e7eb', textAlign: 'center', pointerEvents: 'none' }}>
                {t('preview.control.banner')}
              </div>
            )}
            {showStream && marks.length > 0 && (
              <div style={{ position: 'absolute', inset: 0, pointerEvents: 'none', overflow: 'hidden' }}>
                <style>{`@keyframes preview-ripple{0%{transform:translate(-50%,-50%) scale(.3);opacity:.95}100%{transform:translate(-50%,-50%) scale(1.6);opacity:0}}`}</style>
                {marks.map(m => (
                  <div key={m.id} style={markStyle(m)}>
                    <div style={{ width: 44, height: 44, borderRadius: '50%', border: '2px solid #ef4444', boxShadow: '0 0 0 2px rgba(255,255,255,.55)', animation: 'preview-ripple 900ms ease-out forwards' }} />
                    <div style={{ position: 'absolute', left: 26, top: -10, whiteSpace: 'nowrap', fontSize: 10, fontFamily: 'var(--font-mono)', padding: '1px 6px', borderRadius: 6, background: 'rgba(17,24,39,.85)', color: '#e5e7eb' }}>
                      {m.kind}{m.label ? ` ${m.label.length > 28 ? m.label.slice(0, 28) + '...' : m.label}` : ''}
                    </div>
                  </div>
                ))}
              </div>
            )}
            {!state.mirror.active && (
              <div style={{ ...centerStyle, gap: 8, background: 'rgba(10, 12, 16, 0.72)', color: '#e6e8ee' }}>
                <Bot size={18} style={{ color: '#c9cdd6' }} />
                <div style={{ fontSize: 12, fontWeight: 500 }}>
                  {idleKey ? t(idleKey) : (state.mirror.closed || t('preview.idle.closed'))}
                </div>
                <div style={{ fontSize: 11, color: 'rgba(230, 232, 238, 0.7)' }}>{t('preview.agentHint')}</div>
              </div>
            )}
          </>
        )}
      </div>

      {/* status line */}
      <div style={{ display: 'flex', alignItems: 'center', gap: 8, padding: '4px 10px', borderTop: '1px solid var(--color-border)', fontSize: 10, color: 'var(--text-tertiary)' }}>
        {state.mode === 'agent' ? (
          <span>{state.mirror.active ? t('preview.statusMirroring') : t('preview.statusWaiting')}</span>
        ) : (
          <span>{state.pinnedLive ? t('preview.statusPinned') : t('preview.statusLive')}</span>
        )}
      </div>
    </div>
  )
}

const btnStyle: React.CSSProperties = { fontSize: 11, padding: '3px 8px', borderRadius: 'var(--radius-sm)', border: '1px solid var(--color-border)', background: 'var(--color-primary)', color: '#fff', cursor: 'pointer', display: 'inline-flex', alignItems: 'center', gap: 4 }
const iconBtnStyle: React.CSSProperties = { display: 'inline-flex', alignItems: 'center', justifyContent: 'center', width: 24, height: 24, borderRadius: 'var(--radius-sm)', border: 'none', background: 'transparent', color: 'var(--text-secondary)', cursor: 'pointer', flexShrink: 0 }
const modeBtnStyle: React.CSSProperties = { display: 'inline-flex', alignItems: 'center', gap: 4, fontSize: 11, padding: '3px 8px', borderRadius: 'calc(var(--radius-md) - 2px)', border: 'none', background: 'transparent', color: 'var(--text-secondary)', cursor: 'pointer' }
const modeBtnActive: React.CSSProperties = { background: 'var(--color-card)', color: 'var(--text-primary)', boxShadow: '0 1px 3px rgba(0,0,0,.12)' }
const centerStyle: React.CSSProperties = { position: 'absolute', inset: 0, display: 'flex', flexDirection: 'column', alignItems: 'center', justifyContent: 'center', fontSize: 12, color: 'var(--text-tertiary)', padding: 16 }
