// @vitest-environment jsdom

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, cleanup, act, fireEvent } from '@testing-library/react'

if (typeof globalThis.localStorage === 'undefined' || !globalThis.localStorage) {
  const store: Record<string, string> = {}
  const lsMock = {
    getItem: (k: string) => store[k] ?? null,
    setItem: (k: string, v: string) => { store[k] = v },
    removeItem: (k: string) => { delete store[k] },
    clear: () => { for (const k of Object.keys(store)) delete store[k] },
  }
  Object.defineProperty(globalThis, 'localStorage', { value: lsMock, writable: true, configurable: true })
  if (typeof window !== 'undefined') {
    Object.defineProperty(window, 'localStorage', { value: lsMock, writable: true, configurable: true })
  }
}
if (typeof window !== 'undefined' && !window.matchMedia) {
  Object.defineProperty(window, 'matchMedia', {
    value: () => ({ matches: false, addEventListener: () => {}, removeEventListener: () => {}, addListener: () => {}, removeListener: () => {}, dispatchEvent: () => false }),
    writable: true, configurable: true,
  })
}

const { sessionChangedHandlers, chatViewSessionIdRef } = vi.hoisted(() => ({
  sessionChangedHandlers: [] as Array<(data: any) => void>,
  chatViewSessionIdRef: { current: undefined as string | undefined },
}))

vi.mock('../../wailsjs/runtime/runtime', async (importOriginal) => {
  const actual: any = await importOriginal()
  const stubbed: Record<string, any> = {}
  for (const key of Object.keys(actual)) {
    stubbed[key] = () => Promise.resolve(undefined)
  }
  stubbed.EventsOn = (name: string, cb: (data: any) => void) => {
    if (name === 'session:changed') sessionChangedHandlers.push(cb)
    return () => {}
  }
  return stubbed
})

vi.mock('../../wailsjs/go/main/App', async (importOriginal) => {
  const actual: any = await importOriginal()
  const stubbed: Record<string, any> = {}
  for (const key of Object.keys(actual)) {
    stubbed[key] = vi.fn().mockResolvedValue(undefined)
  }
  return stubbed
})

vi.mock('./ChatView', () => ({
  ChatView: (props: any) => {
    chatViewSessionIdRef.current = props.sessionId
    return null
  },
}))

const { previewSignalRef } = vi.hoisted(() => ({ previewSignalRef: { current: 0 as number } }))
vi.mock('./PreviewPanel', () => ({
  PreviewPanel: (props: any) => {
    previewSignalRef.current = props.openSignal
    return null
  },
}))
vi.mock('./SettingsPage', () => ({ SettingsPage: () => <div data-testid="settings-view" /> }))
vi.mock('./CommandPalette', () => ({ CommandPalette: () => <div data-testid="cmd-palette" /> }))

import { Layout } from './Layout'
import * as App from '../../wailsjs/go/main/App'

const fireSessionChanged = (sessionId: string) => {
  for (const cb of [...sessionChangedHandlers]) cb({ sessionId })
}

afterEach(cleanup)

describe('#646 session:changed stale closure', () => {
  beforeEach(() => {
    sessionChangedHandlers.length = 0
    chatViewSessionIdRef.current = undefined
  })

  it('empty sid after a real session resets the sessionId passed to ChatView', async () => {
    render(<Layout />)

    act(() => fireSessionChanged('sid-123'))
    expect(chatViewSessionIdRef.current).toBe('sid-123')

    act(() => fireSessionChanged(''))

    expect(chatViewSessionIdRef.current).toBe('')
  })

  it('empty sid with no prior session does not manufacture a reset', async () => {
    render(<Layout />)
    act(() => fireSessionChanged(''))
    expect(chatViewSessionIdRef.current).toBeUndefined()
  })
})

describe('advertised global shortcuts (hint audit 2026-12-28)', () => {
  it('⌘, opens Settings, ⌘B from there lands in chat with the sidebar', () => {
    render(<Layout />)
    fireEvent.keyDown(window, { metaKey: true, key: ',', code: 'Comma' })
    expect(document.querySelector('[data-testid="settings-view"]')).toBeTruthy()
    // The sidebar only renders in chat: ⌘B from another view opens chat.
    fireEvent.keyDown(window, { metaKey: true, key: 'b' })
    expect(document.querySelector('[data-testid="settings-view"]')).toBeNull()
  })

  it('⌘⇧P is wired (toggle Preview Panel) and Caps Lock "K" still opens ⌘K', () => {
    render(<Layout />)
    expect(previewSignalRef.current).toBe(0)
    fireEvent.keyDown(window, { metaKey: true, shiftKey: true, key: 'P' })
    expect(previewSignalRef.current).toBe(1)
    // e.key is "K" with Caps Lock on: the lowered compare keeps ⌘K alive.
    fireEvent.keyDown(window, { metaKey: true, key: 'K' })
    expect(document.querySelector('[data-testid="cmd-palette"]')).toBeTruthy()
    fireEvent.keyDown(window, { metaKey: true, key: 'k' })
    expect(document.querySelector('[data-testid="cmd-palette"]')).toBeNull()
  })

  it('⌘⇧[ switches sessions with the "{" a US keyboard reports under Shift', () => {
    render(<Layout />)
    vi.mocked(App.ListSessions).mockClear()
    fireEvent.keyDown(window, { metaKey: true, shiftKey: true, key: '{', code: 'BracketLeft' })
    expect(vi.mocked(App.ListSessions)).toHaveBeenCalledTimes(1)
    vi.mocked(App.ListSessions).mockClear()
    fireEvent.keyDown(window, { metaKey: true, shiftKey: true, key: '}', code: 'BracketRight' })
    expect(vi.mocked(App.ListSessions)).toHaveBeenCalledTimes(1)
  })
})
