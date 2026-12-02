import { useEffect, useReducer, useRef, useState } from 'react'
import { Bot, ExternalLink, Globe, MonitorPlay, Pin, PinOff, RefreshCw, X } from 'lucide-react'
import { EventsOn, BrowserOpenURL } from '../../wailsjs/runtime/runtime'
import * as App from '../../wailsjs/go/main/App'
import { useTranslation } from '../i18n'
import {
  initialPreviewState, loadAutoPolicy, loadDismissedPorts, mirrorIdleKey, previewPort, previewReducer,
  saveAutoPolicy, saveDismissedPort, type AutoPolicy, type MirrorState, type PreviewCandidate, type PreviewState,
} from './previewState'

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
  const dismissedRef = useRef<number[]>(loadDismissedPorts(workspace))
  const prevSignal = useRef(openSignal)

  // Workspace switch: reload the dismissed-port memory.
  useEffect(() => { dismissedRef.current = loadDismissedPorts(workspace) }, [workspace])

  // Open requests from the command palette.
  useEffect(() => {
    if (openSignal !== prevSignal.current) {
      prevSignal.current = openSignal
      dispatch({ type: 'open' })
    }
  }, [openSignal])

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
      dispatch({ type: 'mirror', mirror: { attached: !!ev.attached, active: !!ev.active, url: ev.url || '', closed: ev.closed } })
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
    // Cancel only OUR subscriptions: EventsOff(name) would drop every
    // listener for that event, including ChatView's own chat:stream
    // listener (ChatView stays mounted, hidden, when the view changes).
    return () => { offCandidate?.(); offState?.(); offStream?.() }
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
        <div style={{ flex: 1 }} />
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
            {showStream && <img src={streamUrl} alt="" draggable={false} style={{ width: '100%', height: '100%', objectFit: 'contain', display: 'block', pointerEvents: 'none', background: '#000' }} />}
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
