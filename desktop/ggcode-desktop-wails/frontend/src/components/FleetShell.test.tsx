// @vitest-environment jsdom
// FleetShell (peer-agents US7 / US3): the landing rule - the single-instance
// UI when no fleet is present (or with the home agent alone), the Room with
// its agents list when two workers exist - and the agent panel with its
// "← Room" back button (FleetOpenAgent on open, FleetBack on back).

import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { render, screen, fireEvent, cleanup, act, waitFor } from '@testing-library/react'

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

const harness = vi.hoisted(() => ({
  frameHandlers: [] as Array<(frame: any) => void>,
  roster: [] as any[],
  calls: [] as Array<[string, ...unknown[]]>,
  openAgentImpl: null as null | ((name: string) => Promise<any>),
}))

vi.mock('../../wailsjs/runtime/runtime', async (importOriginal) => {
  const actual: any = await importOriginal()
  const stubbed: Record<string, any> = {}
  for (const key of Object.keys(actual)) stubbed[key] = () => Promise.resolve(undefined)
  stubbed.EventsOn = (name: string, cb: (data: any) => void) => {
    if (name === 'fleet:frame') harness.frameHandlers.push(cb)
    return () => {}
  }
  return stubbed
})

vi.mock('../../wailsjs/go/main/App', async (importOriginal) => {
  const actual: any = await importOriginal()
  const stubbed: Record<string, any> = {}
  for (const key of Object.keys(actual)) stubbed[key] = vi.fn().mockResolvedValue(undefined)
  stubbed.FleetAgents = vi.fn(async () => { harness.calls.push(['FleetAgents']); return harness.roster })
  stubbed.FleetBoard = vi.fn(async () => [])
  stubbed.FleetOpenAgent = vi.fn(async (name: string) => {
    harness.calls.push(['FleetOpenAgent', name])
    if (harness.openAgentImpl) return harness.openAgentImpl(name)
    return { name, role: 'dev', status: 'idle', isRoom: false, unread: 0, approvals: 0, canClose: true }
  })
  stubbed.FleetBack = vi.fn(async () => { harness.calls.push(['FleetBack']) })
  stubbed.FleetPost = vi.fn(async (text: string, agent: string) => { harness.calls.push(['FleetPost', text, agent]) })
  stubbed.FleetClose = vi.fn(async (name: string) => { harness.calls.push(['FleetClose', name]) })
  stubbed.FleetCatchUp = vi.fn(async (agent: string) => { harness.calls.push(['FleetCatchUp', agent]) })
  stubbed.GetAvailableModels = vi.fn(async () => ['glm-5'])
  return stubbed
})

vi.mock('./TopDragBar', () => ({ TopDragBar: () => null }))
vi.mock('./Layout', () => ({
  Layout: ({ onOpenRoom, hideDragBar }: any) => (
    <div data-testid="layout-stub" data-hide-drag-bar={hideDragBar ? '1' : '0'}>
      {onOpenRoom && <button data-testid="layout-room-button" onClick={onOpenRoom}>room</button>}
    </div>
  ),
}))

import { FleetShell } from './FleetShell'

const fire = (frame: any) => { for (const cb of [...harness.frameHandlers]) cb(frame) }

const homeSpawn = { type: 'agent_spawn', agent: 'home', role: 'main', workspace: '/host', home: true, status: 'idle' }
const aliceSpawn = { type: 'agent_spawn', agent: 'alice', role: 'dev', workspace: '/host/.ggcode/worktrees/alice', model: 'glm-4.7', status: 'working' }
const bobSpawn = { type: 'agent_spawn', agent: 'bob', role: 'reviewer', workspace: '/host/.ggcode/worktrees/bob', model: 'glm-5', status: 'idle' }
const replayDone = { type: 'fleet_replay_done', cursor: 'room=0' }

beforeEach(() => {
  harness.frameHandlers.length = 0
  harness.calls.length = 0
  harness.roster = []
  harness.openAgentImpl = null
})

afterEach(cleanup)

describe('FleetShell landing rule', () => {
  it('keeps the single-instance UI when no fleet is present', async () => {
    render(<FleetShell />)
    await waitFor(() => expect(screen.getByTestId('layout-stub')).toBeTruthy())
    expect(screen.queryByTestId('room-view')).toBeNull()
    expect(screen.queryByTestId('layout-room-button')).toBeNull()
  })

  it('lands on the Room once two workers exist, listing both agents with their workspaces', async () => {
    harness.roster = [{ name: 'home', role: 'main', status: 'idle', workspace: '/host', home: true, isRoom: false, unread: 0, approvals: 0, canClose: false }]
    render(<FleetShell />)
    await waitFor(() => expect(screen.getByTestId('layout-stub')).toBeTruthy())
    // No frame yet: the fleet is not known to be present, the Room button is absent.
    expect(screen.queryByTestId('layout-room-button')).toBeNull()
    // The replay closes and the home agent is announced: one agent alone keeps
    // the single-instance UI, but the Room is now reachable.
    act(() => { fire(replayDone); fire(homeSpawn) })
    await waitFor(() => expect(screen.getByTestId('layout-room-button')).toBeTruthy())
    expect(screen.queryByTestId('room-view')).toBeNull()

    act(() => { fire(aliceSpawn); fire(bobSpawn) })
    const room = await waitFor(() => screen.getByTestId('room-view'))
    expect(room).toBeTruthy()
    expect(screen.queryByTestId('layout-stub')).toBeNull()
    const names = screen.getAllByTestId(/^room-agent-/).map(el => el.getAttribute('data-testid'))
    expect(names).toEqual(['room-agent-home', 'room-agent-alice', 'room-agent-bob'])
    expect(screen.getByTestId('agent-workspace-alice').textContent).toContain('worktrees/alice')
    expect(screen.getByTestId('agent-workspace-bob').textContent).toContain('worktrees/bob')
    // The status word is translated by the shell's provider (system locale).
    expect(['working', '工作中']).toContain(screen.getByTestId('agent-status-word-alice').textContent)
  })

  it('opens the Room from the single view with one agent and toggles back with Alt+R', async () => {
    harness.roster = [{ name: 'home', role: 'main', status: 'idle', workspace: '/host', home: true, isRoom: false, unread: 0, approvals: 0, canClose: false }]
    render(<FleetShell />)
    await waitFor(() => expect(screen.getByTestId('layout-stub')).toBeTruthy())
    act(() => { fire(replayDone); fire(homeSpawn) })
    fireEvent.click(await screen.findByTestId('layout-room-button'))
    await waitFor(() => expect(screen.getByTestId('room-view')).toBeTruthy())
    // A roster update must not kick the human out of the Room they opened.
    act(() => { fire({ type: 'agent_status', agent: 'home', status: 'working', unread: 0, approvals: 0 }) })
    expect(screen.getByTestId('room-view')).toBeTruthy()
    // Alt+R toggles back to the single view while the Room is not the landing view.
    fireEvent.keyDown(window, { key: 'r', altKey: true })
    await waitFor(() => expect(screen.getByTestId('layout-stub')).toBeTruthy())
    expect(screen.queryByTestId('room-view')).toBeNull()
  })

  it('opens the agent panel with a back button and returns to the Room', async () => {
    harness.roster = [{ name: 'home', role: 'main', status: 'idle', workspace: '/host', home: true, isRoom: false, unread: 0, approvals: 0, canClose: false }]
    render(<FleetShell />)
    await waitFor(() => expect(screen.getByTestId('layout-stub')).toBeTruthy())
    act(() => { fire(replayDone); fire(homeSpawn); fire(aliceSpawn); fire(bobSpawn) })
    await waitFor(() => expect(screen.getByTestId('room-view')).toBeTruthy())

    fireEvent.click(screen.getByTestId('room-agent-alice'))
    await waitFor(() => expect(screen.getByTestId('agent-panel')).toBeTruthy())
    expect(harness.calls).toContainEqual(['FleetOpenAgent', 'alice'])
    expect(screen.getByTestId('agent-panel-name').textContent).toBe('alice')
    const back = screen.getByTestId('agent-back')
    expect(back.getAttribute('title')).toContain('Alt+R')
    fireEvent.click(back)
    await waitFor(() => expect(screen.getByTestId('room-view')).toBeTruthy())
    expect(harness.calls).toContainEqual(['FleetBack'])

    // Alt+R from the Room goes back to the last panel; Alt+B shows the Board.
    fireEvent.click(screen.getByTestId('room-agent-bob'))
    await waitFor(() => expect(screen.getByTestId('agent-panel')).toBeTruthy())
    fireEvent.keyDown(window, { key: 'r', altKey: true })
    await waitFor(() => expect(screen.getByTestId('room-view')).toBeTruthy())
    fireEvent.keyDown(window, { key: 'b', altKey: true })
    await waitFor(() => expect(screen.getByTestId('board-view')).toBeTruthy())
  })

  it('shows the home agent panel as the single-instance UI under the back header', async () => {
    harness.roster = [{ name: 'home', role: 'main', status: 'idle', workspace: '/host', home: true, isRoom: false, unread: 0, approvals: 0, canClose: false }]
    render(<FleetShell />)
    await waitFor(() => expect(screen.getByTestId('layout-stub')).toBeTruthy())
    act(() => { fire(replayDone); fire(homeSpawn); fire(aliceSpawn); fire(bobSpawn) })
    await waitFor(() => expect(screen.getByTestId('room-view')).toBeTruthy())
    // The roster row of the home agent is not closable; opening it shows the Layout under the header.
    harness.openAgentImpl = async (name: string) => ({ name, role: 'main', status: 'idle', workspace: '/host', home: true, isRoom: false, unread: 0, approvals: 0, canClose: false })
    const homeRow = screen.getByTestId('room-agent-home')
    fireEvent.click(homeRow.querySelector('button.room-agent-open')!)
    await waitFor(() => expect(screen.getByTestId('home-agent-panel')).toBeTruthy())
    expect(screen.getByTestId('layout-stub').getAttribute('data-hide-drag-bar')).toBe('1')
    expect(screen.getByTestId('agent-back')).toBeTruthy()
  })

  it('surfaces a rejected action as the error text', async () => {
    harness.roster = [{ name: 'home', role: 'main', status: 'idle', workspace: '/host', home: true, isRoom: false, unread: 0, approvals: 0, canClose: false }]
    const { FleetPost } = await import('../../wailsjs/go/main/App')
    vi.mocked(FleetPost).mockRejectedValueOnce(new Error('fleet: unknown action "room_post"'))
    render(<FleetShell />)
    await waitFor(() => expect(screen.getByTestId('layout-stub')).toBeTruthy())
    act(() => { fire(replayDone); fire(homeSpawn); fire(aliceSpawn); fire(bobSpawn) })
    await waitFor(() => expect(screen.getByTestId('room-view')).toBeTruthy())
    fireEvent.change(screen.getByTestId('room-compose'), { target: { value: 'hello' } })
    fireEvent.click(screen.getByTestId('room-send'))
    await waitFor(() => expect(screen.getByTestId('fleet-error').textContent).toContain('fleet: unknown action "room_post"'))
  })
})
