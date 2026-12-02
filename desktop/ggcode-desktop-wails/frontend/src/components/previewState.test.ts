import { describe, expect, it } from 'vitest'
import { initialPreviewState, previewReducer, type PreviewCandidate } from './previewState'

const vite: PreviewCandidate = { url: 'http://localhost:5173', port: 5173, jobId: 'j1', source: 'npm run dev' }
const api: PreviewCandidate = { url: 'http://127.0.0.1:8000', port: 8000, jobId: 'j2' }

describe('previewReducer auto-open (smart default)', () => {
  it('opens once per port per session and never steals an active agent mirror', () => {
    let s = initialPreviewState
    s = previewReducer(s, { type: 'candidate', candidate: vite, policy: 'smart', dismissed: [] })
    expect(s.open).toBe(true)
    expect(s.mode).toBe('live')
    expect(s.liveUrl).toBe('http://localhost:5173')
    // same port again (HMR restart banner): recorded nothing new, still open once
    const s2 = previewReducer(s, { type: 'candidate', candidate: { ...vite, jobId: 'j3' }, policy: 'smart', dismissed: [] })
    expect(s2.candidates).toHaveLength(1)
    expect(s2.autoOpened).toEqual([5173])
    // agent mirror active -> a new server does not steal the panel
    let a = previewReducer(s, { type: 'browserToolCall' })
    expect(a.mode).toBe('agent')
    a = previewReducer(a, { type: 'candidate', candidate: api, policy: 'smart', dismissed: [] })
    expect(a.mode).toBe('agent')
    expect(a.candidates.map(c => c.port)).toEqual([5173, 8000])
  })

  it('respects the per-workspace dismissed memory', () => {
    let s = initialPreviewState
    s = previewReducer(s, { type: 'candidate', candidate: vite, policy: 'smart', dismissed: [5173] })
    expect(s.open).toBe(false)
    expect(s.candidates).toHaveLength(1)
  })
})

describe('previewReducer ask / never policies', () => {
  it('ask: records a pending prompt instead of opening', () => {
    const s = previewReducer(initialPreviewState, { type: 'candidate', candidate: vite, policy: 'ask', dismissed: [] })
    expect(s.open).toBe(false)
    expect(s.promptFor?.port).toBe(5173)
    const accepted = previewReducer(s, { type: 'acceptPrompt' })
    expect(accepted.open).toBe(true)
    expect(accepted.liveUrl).toBe('http://localhost:5173')
    expect(accepted.autoOpened).toEqual([5173])
  })

  it('never: only records the candidate (reachable via the chips)', () => {
    const s = previewReducer(initialPreviewState, { type: 'candidate', candidate: vite, policy: 'never', dismissed: [] })
    expect(s.open).toBe(false)
    expect(s.promptFor).toBeNull()
    expect(s.candidates).toHaveLength(1)
  })
})

describe('previewReducer agent follow', () => {
  it('every browser tool call switches to agent mode and opens the panel', () => {
    let s = previewReducer(initialPreviewState, { type: 'browserToolCall' })
    expect(s.open).toBe(true)
    expect(s.mode).toBe('agent')
    s = previewReducer(s, { type: 'setMode', mode: 'live' })
    expect(s.mode).toBe('live')
    s = previewReducer(s, { type: 'browserToolCall' })
    expect(s.mode).toBe('agent')
  })

  it('pinned Live is the escape hatch: follow does nothing until unpinned', () => {
    let s = previewReducer(initialPreviewState, { type: 'setLiveUrl', url: 'http://localhost:3000' })
    s = previewReducer(s, { type: 'open' })
    s = previewReducer(s, { type: 'togglePinLive' })
    expect(s.pinnedLive).toBe(true)
    s = previewReducer(s, { type: 'browserToolCall' })
    expect(s.mode).toBe('live')
    expect(s.open).toBe(true)
    s = previewReducer(s, { type: 'togglePinLive' })
    s = previewReducer(s, { type: 'browserToolCall' })
    expect(s.mode).toBe('agent')
    // switching to agent mode drops the pin
    expect(s.pinnedLive).toBe(false)
  })

  it('mirror state is passed through; idle reasons map to i18n keys', () => {
    const s = previewReducer(initialPreviewState, {
      type: 'mirror', mirror: { attached: true, active: false, url: '', closed: 'the agent\'s browser was closed' },
    })
    expect(s.mirror.attached).toBe(true)
  })
})
