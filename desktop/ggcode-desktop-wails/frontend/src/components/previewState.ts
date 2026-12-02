// Preview panel state machine (docs/design/desktop-preview-panel.md §5).
// Pure reducer so the auto-open / follow rules are unit-tested without React.
import type { TranslationKey } from '../i18n'

export type PreviewMode = 'live' | 'agent'
export type AutoPolicy = 'smart' | 'ask' | 'never'

export interface PreviewCandidate {
  url: string
  port: number
  jobId: string
  source?: string
}

export interface MirrorState {
  attached: boolean
  active: boolean
  url: string
  closed?: string
  vw?: number
  vh?: number
}

export interface PreviewState {
  open: boolean
  mode: PreviewMode
  pinnedLive: boolean
  liveUrl: string
  liveKey: number // bump to remount the iframe (refresh)
  candidates: PreviewCandidate[]
  mirror: MirrorState
  autoOpened: number[] // ports auto-opened this session (smart policy: once)
  promptFor: PreviewCandidate | null // 'ask' policy: pending "Open?" prompt
}

export const initialPreviewState: PreviewState = {
  open: false,
  mode: 'live',
  pinnedLive: false,
  liveUrl: '',
  liveKey: 0,
  candidates: [],
  mirror: { attached: false, active: false, url: '' },
  autoOpened: [],
  promptFor: null,
}

export type PreviewAction =
  | { type: 'candidate'; candidate: PreviewCandidate; policy: AutoPolicy; dismissed: number[] }
  | { type: 'browserToolCall' }
  | { type: 'mirror'; mirror: MirrorState }
  | { type: 'setMode'; mode: PreviewMode }
  | { type: 'togglePinLive' }
  | { type: 'setLiveUrl'; url: string }
  | { type: 'refresh' }
  | { type: 'openCandidate'; url: string }
  | { type: 'acceptPrompt' }
  | { type: 'dismissPrompt' }
  | { type: 'open' }
  | { type: 'close' }

export function previewPort(url: string): number {
  try {
    return new URL(url).port ? Number(new URL(url).port) : (url.startsWith('https') ? 443 : 80)
  } catch {
    return 0
  }
}

export function previewReducer(s: PreviewState, a: PreviewAction): PreviewState {
  switch (a.type) {
    case 'candidate': {
      const port = a.candidate.port || previewPort(a.candidate.url)
      const cand = { ...a.candidate, port }
      // One candidate per port (first banner wins).
      if (s.candidates.some(c => c.port === port)) return s
      const candidates = [...s.candidates, cand]
      const agentBusy = s.open && s.mode === 'agent'
      const dismissed = a.dismissed.includes(port)
      const alreadyOpened = s.autoOpened.includes(port)
      if (a.policy === 'smart' && !dismissed && !alreadyOpened && !agentBusy) {
        // Smart default: open once per port per session, as the right-hand
        // panel, never stealing an active agent mirror.
        return { ...s, candidates, open: true, mode: 'live', liveUrl: cand.url, autoOpened: [...s.autoOpened, port], promptFor: null }
      }
      if (a.policy === 'ask' && !dismissed && !alreadyOpened && !s.promptFor) {
        return { ...s, candidates, promptFor: cand }
      }
      return { ...s, candidates }
    }
    case 'browserToolCall': {
      // Always follow the agent's browser unless the user pinned Live.
      if (s.pinnedLive) return s
      return { ...s, open: true, mode: 'agent', promptFor: null }
    }
    case 'mirror':
      return { ...s, mirror: a.mirror }
    case 'setMode':
      if (s.mode === a.mode) return s
      return { ...s, mode: a.mode, pinnedLive: a.mode === 'agent' ? false : s.pinnedLive }
    case 'togglePinLive':
      if (s.mode !== 'live') return s
      return { ...s, pinnedLive: !s.pinnedLive }
    case 'setLiveUrl':
      return { ...s, liveUrl: a.url, mode: 'live' }
    case 'refresh':
      return { ...s, liveKey: s.liveKey + 1 }
    case 'openCandidate':
      return { ...s, open: true, mode: 'live', liveUrl: a.url, promptFor: null }
    case 'acceptPrompt': {
      if (!s.promptFor) return s
      const port = s.promptFor.port
      return { ...s, open: true, mode: 'live', liveUrl: s.promptFor.url, promptFor: null, autoOpened: [...s.autoOpened, port] }
    }
    case 'dismissPrompt':
      return { ...s, promptFor: null }
    case 'open':
      return { ...s, open: true }
    case 'close':
      // Closing in agent mode also leaves the mirror (the caller detaches);
      // closing in live mode is just hiding - the dismissed-port memory is
      // persisted by the caller, not stored here.
      return { ...s, open: false, mode: s.mode === 'agent' ? 'agent' : 'live', promptFor: null }
    default:
      return s
  }
}

// Dismissed-port memory: per workspace, localStorage-backed.
const DISMISSED_PREFIX = 'ggcode.preview.dismissed.'
const POLICY_KEY = 'ggcode.preview.policy'

export function loadDismissedPorts(workspace: string): number[] {
  try {
    const raw = localStorage.getItem(DISMISSED_PREFIX + (workspace || 'default'))
    const arr = raw ? JSON.parse(raw) : []
    return Array.isArray(arr) ? arr.filter(n => typeof n === 'number') : []
  } catch {
    return []
  }
}

export function saveDismissedPort(workspace: string, port: number) {
  if (!port) return
  try {
    const cur = loadDismissedPorts(workspace)
    if (cur.includes(port)) return
    localStorage.setItem(DISMISSED_PREFIX + (workspace || 'default'), JSON.stringify([...cur, port].slice(-50)))
  } catch { /* storage unavailable: memory-only */ }
}

export function loadAutoPolicy(): AutoPolicy {
  try {
    const v = localStorage.getItem(POLICY_KEY)
    return v === 'ask' || v === 'never' ? v : 'smart'
  } catch {
    return 'smart'
  }
}

export function saveAutoPolicy(p: AutoPolicy) {
  try { localStorage.setItem(POLICY_KEY, p) } catch { /* ignore */ }
}

// The three mirror-idle reasons the Go side reports (browser_view.go),
// mapped to i18n keys; anything else is shown verbatim.
export function mirrorIdleKey(closed: string | undefined): TranslationKey | null {
  switch (closed) {
    case 'waiting for the agent\'s first browser action': return 'preview.idle.firstAction'
    case 'waiting for the agent\'s browser tab': return 'preview.idle.tab'
    case 'the agent\'s browser was closed': return 'preview.idle.closed'
    default: return null
  }
}
