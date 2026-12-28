// @vitest-environment jsdom
// FleetShell (peer-agents US7 / US3): the landing rule - the single-instance
// UI when no fleet is present, the Room as soon as the roster names two
// workers (no frame needed, and a replay never flips the view), the agent
// panel with its "← Room" back button (FleetOpenAgent on open, FleetBack on
// back), the macOS Option+R / Option+B keys, the replay on mount and on a
// workspace change, a refused spawn kept inside the dialog, and the
// capabilities that say up front that nothing can be spawned.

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
  workspaceHandlers: [] as Array<(event: any) => void>,
  roster: [] as any[],
  calls: [] as Array<[string, ...unknown[]]>,
  openAgentImpl: null as null | ((name: string) => Promise<any>),
  spawnImpl: null as null | ((req: any) => Promise<any>),
  caps: null as null | { canSpawn: boolean },
}))

vi.mock('../../wailsjs/runtime/runtime', async (importOriginal) => {
  const actual: any = await importOriginal()
  const stubbed: Record<string, any> = {}
  for (const key of Object.keys(actual)) stubbed[key] = () => Promise.resolve(undefined)
  stubbed.EventsOn = (name: string, cb: (data: any) => void) => {
    if (name === 'fleet:frame') harness.frameHandlers.push(cb)
    if (name === 'workspace:changed') harness.workspaceHandlers.push(cb)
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
  stubbed.FleetReplay = vi.fn(async () => { harness.calls.push(['FleetReplay']) })
  stubbed.FleetCapabilities = vi.fn(async () => { harness.calls.push(['FleetCapabilities']); return harness.caps ?? { canSpawn: true } })
  stubbed.FleetOpenAgent = vi.fn(async (name: string) => {
    harness.calls.push(['FleetOpenAgent', name])
    if (harness.openAgentImpl) return harness.openAgentImpl(name)
    return { name, role: 'dev', status: 'idle', isRoom: false, unread: 0, approvals: 0, canClose: true }
  })
  stubbed.FleetSpawn = vi.fn(async (req: any) => {
    harness.calls.push(['FleetSpawn', req])
    if (harness.spawnImpl) return harness.spawnImpl(req)
    return { name: req.name || req.role, role: req.role, status: 'idle', workspace: req.workspace, isRoom: false, unread: 0, approvals: 0, canClose: true }
  })
  stubbed.FleetBack = vi.fn(async () => { harness.calls.push(['FleetBack']) })
  stubbed.FleetPost = vi.fn(async (text: string, agent: string) => { harness.calls.push(['FleetPost', text, agent]) })
  stubbed.FleetClose = vi.fn(async (name: string) => { harness.calls.push(['FleetClose', name]) })
  stubbed.FleetCatchUp = vi.fn(async (agent: string, prompt: string, roomPrompt: string) => { harness.calls.push(['FleetCatchUp', agent, prompt, roomPrompt]) })
  stubbed.FleetAction = vi.fn(async (action: string, payload: string) => { harness.calls.push(['FleetAction', action, payload]); return '' })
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
const fireWorkspace = (event: any) => { for (const cb of [...harness.workspaceHandlers]) cb(event) }

const homeRow = { name: 'home', role: 'main', status: 'idle', workspace: '/host', home: true, isRoom: false, unread: 0, approvals: 0, canClose: false }
const homeSpawn = { type: 'agent_spawn', agent: 'home', role: 'main', workspace: '/host', home: true, status: 'idle' }
const aliceSpawn = { type: 'agent_spawn', agent: 'alice', role: 'dev', workspace: '/host/.ggcode/worktrees/alice', model: 'glm-4.7', status: 'working' }
const bobSpawn = { type: 'agent_spawn', agent: 'bob', role: 'reviewer', workspace: '/host/.ggcode/worktrees/bob', model: 'glm-5', status: 'idle' }
const replayDone = { type: 'fleet_replay_done', cursor: 'room=0' }
const roster = (...agents: any[]) => agents.map(a => ({ isRoom: false, unread: 0, approvals: 0, canClose: true, status: 'idle', ...a }))

beforeEach(() => {
  harness.frameHandlers.length = 0
  harness.workspaceHandlers.length = 0
  harness.calls.length = 0
  harness.roster = []
  harness.openAgentImpl = null
  harness.spawnImpl = null
  harness.caps = null
})

afterEach(cleanup)

describe('FleetShell landing rule', () => {
  it('keeps the single-instance UI when no fleet is present, and still asks for the replay and the capabilities', async () => {
    render(<FleetShell />)
    await waitFor(() => expect(screen.getByTestId('layout-stub')).toBeTruthy())
    await waitFor(() => expect(harness.calls).toContainEqual(['FleetReplay']))
    expect(harness.calls).toContainEqual(['FleetCapabilities'])
    expect(screen.queryByTestId('room-view')).toBeNull()
    expect(screen.queryByTestId('layout-room-button')).toBeNull()
  })

  // P0-2: the startup replay ran before this subscription; the roster alone
  // (two workers) lands on the Room, and the replay the mount asks for opens
  // with fleet_reset - which must not flip the view before its frames land.
  it('lands on the Room from the roster alone (no frame) and a replay never flips the view', async () => {
    harness.roster = roster(homeRow, { name: 'alice', role: 'dev', workspace: '/host/.ggcode/worktrees/alice', model: 'glm-4.7' }, { name: 'bob', role: 'reviewer', workspace: '/host/.ggcode/worktrees/bob', model: 'glm-5' })
    render(<FleetShell />)
    const room = await waitFor(() => screen.getByTestId('room-view'))
    expect(room).toBeTruthy()
    expect(screen.queryByTestId('layout-stub')).toBeNull()
    const names = screen.getAllByTestId(/^room-agent-/).map(el => el.getAttribute('data-testid'))
    expect(names).toEqual(['room-agent-home', 'room-agent-alice', 'room-agent-bob'])
    expect(screen.getByTestId('agent-workspace-alice').textContent).toContain('worktrees/alice')
    expect(screen.getByTestId('agent-workspace-bob').textContent).toContain('worktrees/bob')

    // The replay of the mount: reset (frames follow), the roster, done - the
    // human stays in the Room throughout.
    act(() => { fire({ type: 'fleet_reset', replay: true }) })
    expect(screen.getByTestId('room-view')).toBeTruthy()
    act(() => { fire(homeSpawn); fire(aliceSpawn); fire(bobSpawn); fire(replayDone) })
    expect(screen.getByTestId('room-view')).toBeTruthy()
    // The status word is translated by the shell's provider (system locale).
    expect(['working', '工作中']).toContain(screen.getByTestId('agent-status-word-alice').textContent)

    // A live roster update must not kick the human out of the Room either.
    act(() => { fire({ type: 'agent_status', agent: 'alice', status: 'working', unread: 0, approvals: 0 }) })
    expect(screen.getByTestId('room-view')).toBeTruthy()

    // A lone reset (the workspace closed its Room): the Room goes, the single
    // view returns, and so does the absence of the Room button.
    act(() => { fire({ type: 'fleet_reset' }) })
    await waitFor(() => expect(screen.getByTestId('layout-stub')).toBeTruthy())
    expect(screen.queryByTestId('room-view')).toBeNull()
    expect(screen.queryByTestId('layout-room-button')).toBeNull()
  })

  it('offers the Room from the roster with one agent (no frame) and toggles it with macOS Option+R, Option+B opens the Board', async () => {
    harness.roster = roster(homeRow)
    render(<FleetShell />)
    await waitFor(() => expect(screen.getByTestId('layout-stub')).toBeTruthy())
    // No frame yet, but the roster names an agent: the fleet is present.
    expect(screen.queryByTestId('room-view')).toBeNull()
    fireEvent.click(await screen.findByTestId('layout-room-button'))
    await waitFor(() => expect(screen.getByTestId('room-view')).toBeTruthy())
    // A roster update must not kick the human out of the Room they opened.
    act(() => { fire(replayDone); fire(homeSpawn) })
    act(() => { fire({ type: 'agent_status', agent: 'home', status: 'working', unread: 0, approvals: 0 }) })
    expect(screen.getByTestId('room-view')).toBeTruthy()
    // macOS: Option+R reports the glyph "®" as e.key and KeyR as e.code.
    fireEvent.keyDown(window, { altKey: true, code: 'KeyR', key: '®' })
    await waitFor(() => expect(screen.getByTestId('layout-stub')).toBeTruthy())
    expect(screen.queryByTestId('room-view')).toBeNull()
    // The legacy e.key match stays for a keyboard that reports no code.
    fireEvent.click(screen.getByTestId('layout-room-button'))
    await waitFor(() => expect(screen.getByTestId('room-view')).toBeTruthy())
    fireEvent.keyDown(window, { altKey: true, key: 'r', code: '' })
    await waitFor(() => expect(screen.getByTestId('layout-stub')).toBeTruthy())
    // Option+B ("˘") opens the Board.
    fireEvent.keyDown(window, { altKey: true, code: 'KeyB', key: '˘' })
    await waitFor(() => expect(screen.getByTestId('board-view')).toBeTruthy())
  })

  it('Option+R typed into a field stays typing: the Room does not navigate away', async () => {
    harness.roster = roster(homeRow)
    render(<FleetShell />)
    await waitFor(() => expect(screen.getByTestId('layout-stub')).toBeTruthy())
    fireEvent.click(await screen.findByTestId('layout-room-button'))
    await waitFor(() => expect(screen.getByTestId('room-view')).toBeTruthy())
    const field = document.createElement('input')
    document.body.appendChild(field)
    fireEvent.keyDown(field, { altKey: true, code: 'KeyR', key: '®' })
    fireEvent.keyDown(field, { altKey: true, code: 'KeyB', key: '˘' })
    expect(screen.getByTestId('room-view')).toBeTruthy()
    expect(screen.queryByTestId('board-view')).toBeNull()
    field.remove()
  })

  it('opens the agent panel with a back button and returns to the Room', async () => {
    harness.roster = roster(homeRow)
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
    harness.roster = roster(homeRow)
    render(<FleetShell />)
    await waitFor(() => expect(screen.getByTestId('layout-stub')).toBeTruthy())
    act(() => { fire(replayDone); fire(homeSpawn); fire(aliceSpawn); fire(bobSpawn) })
    await waitFor(() => expect(screen.getByTestId('room-view')).toBeTruthy())
    // The roster row of the home agent is not closable; opening it shows the Layout under the header.
    harness.openAgentImpl = async (name: string) => ({ name, role: 'main', status: 'idle', workspace: '/host', home: true, isRoom: false, unread: 0, approvals: 0, canClose: false })
    const homeRowEl = screen.getByTestId('room-agent-home')
    fireEvent.click(homeRowEl.querySelector('button.room-agent-open')!)
    await waitFor(() => expect(screen.getByTestId('home-agent-panel')).toBeTruthy())
    expect(screen.getByTestId('layout-stub').getAttribute('data-hide-drag-bar')).toBe('1')
    expect(screen.getByTestId('agent-back')).toBeTruthy()
  })

  it('surfaces a rejected action as the error text', async () => {
    harness.roster = roster(homeRow)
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

  // P1-5: a workspace switch must not merge two Rooms - the frontend asks the
  // bridge for the replay (which opens with fleet_reset) when it changes.
  it('asks for the replay again on workspace:changed', async () => {
    render(<FleetShell />)
    await waitFor(() => expect(harness.calls.filter(c => c[0] === 'FleetReplay')).toHaveLength(1))
    act(() => { fireWorkspace({ workDir: '/other' }) })
    expect(harness.calls.filter(c => c[0] === 'FleetReplay')).toHaveLength(2)
  })

  // P1-4: the builder's refusal ("cannot build another agent's runtime yet")
  // shows inside the dialog; the Room's error bar stays clear.
  it('keeps a refused spawn inside the dialog, not in the Room error bar', async () => {
    harness.roster = roster(homeRow, { name: 'alice', role: 'dev', workspace: '/host/.ggcode/worktrees/alice' }, { name: 'bob', role: 'reviewer', workspace: '/host/.ggcode/worktrees/bob' })
    harness.spawnImpl = async () => { throw new Error("the desktop process cannot build another agent's runtime yet; start it from a ggcode TUI session on this workspace") }
    render(<FleetShell />)
    await waitFor(() => expect(screen.getByTestId('room-view')).toBeTruthy())
    fireEvent.click(screen.getByTestId('room-spawn'))
    await waitFor(() => expect(screen.getByTestId('spawn-dialog')).toBeTruthy())
    fireEvent.change(screen.getByTestId('spawn-charter'), { target: { value: 'fix the login flow' } })
    fireEvent.change(screen.getByTestId('spawn-workspace'), { target: { value: '/host/.ggcode/worktrees/carol' } })
    fireEvent.click(screen.getByTestId('spawn-submit'))
    await waitFor(() => expect(screen.getByTestId('spawn-error').textContent).toContain('cannot build'))
    // The dialog stays open with its error; the Room never showed it.
    expect(screen.getByTestId('spawn-dialog')).toBeTruthy()
    expect(screen.queryByTestId('fleet-error')).toBeNull()
    expect(harness.calls.find(c => c[0] === 'FleetSpawn')?.[1]).toMatchObject({ charter: 'fix the login flow', workspace: '/host/.ggcode/worktrees/carol' })
  })

  it('says up front that nothing can be spawned here when the capabilities say so (canSpawn false)', async () => {
    harness.caps = { canSpawn: false }
    harness.roster = roster(homeRow, { name: 'alice', role: 'dev', workspace: '/host/.ggcode/worktrees/alice' }, { name: 'bob', role: 'reviewer', workspace: '/host/.ggcode/worktrees/bob' })
    render(<FleetShell />)
    await waitFor(() => expect(screen.getByTestId('room-view')).toBeTruthy())
    // The Room's Spawn button is labelled, not promising.
    await waitFor(() => expect(['Spawn unavailable', '无法创建 agent', '無法建立 agent']).toContain(screen.getByTestId('room-spawn').textContent?.trim()))
    expect(screen.getByTestId('room-spawn').getAttribute('aria-disabled')).toBe('true')
    // The dialog explains and keeps Submit disabled - a filled form changes nothing.
    fireEvent.click(screen.getByTestId('room-spawn'))
    const notice = await screen.findByTestId('spawn-unavailable')
    expect(notice.textContent).toMatch(/cannot start another agent|无法在这里启动另一个 agent|無法在這裡啟動另一個 agent/)
    const submit = screen.getByTestId('spawn-submit') as HTMLButtonElement
    expect(submit.disabled).toBe(true)
    fireEvent.change(screen.getByTestId('spawn-charter'), { target: { value: 'fix the login flow' } })
    fireEvent.change(screen.getByTestId('spawn-workspace'), { target: { value: '/host/.ggcode/worktrees/carol' } })
    expect((screen.getByTestId('spawn-submit') as HTMLButtonElement).disabled).toBe(true)
    fireEvent.click(screen.getByTestId('spawn-submit'))
    expect(harness.calls.some(c => c[0] === 'FleetSpawn')).toBe(false)
  })

  it('titles the Room with its name from room_meta, switches Room mode (a two-step off) and renames through FleetAction', async () => {
    harness.roster = roster(homeRow, { name: 'alice', role: 'dev', workspace: '/host/.ggcode/worktrees/alice' })
    render(<FleetShell />)
    await waitFor(() => expect(screen.getByTestId('room-view')).toBeTruthy())
    act(() => { fire({ type: 'room_meta', gen: 0 }); fire(replayDone) })
    expect(screen.getByTestId('room-title').textContent).toBe('Room')
    act(() => { fire({ type: 'room_meta', gen: 0, name: 'nova', on: true }) })
    await waitFor(() => expect(screen.getByTestId('room-title').textContent).toContain('nova'))
    expect(screen.getByTestId('room-mode').textContent).toMatch(/Turn off Room mode|关闭 Room 模式|關閉 Room 模式/)
    // Turning Room mode off deletes the Room: the first click arms, the second sends.
    fireEvent.click(screen.getByTestId('room-mode'))
    expect(harness.calls.some(c => c[0] === 'FleetAction')).toBe(false)
    fireEvent.click(screen.getByTestId('room-mode'))
    await waitFor(() => expect(harness.calls.some(c => c[0] === 'FleetAction' && c[1] === 'room_mode')).toBe(true))
    expect(harness.calls.find(c => c[0] === 'FleetAction')![2]).toBe(JSON.stringify({ on: false }))
    // Rename: the name box replaces the button; Enter sends the name.
    fireEvent.click(screen.getByTestId('room-rename'))
    const input = screen.getByTestId('room-name-input') as HTMLInputElement
    fireEvent.change(input, { target: { value: 'orbit' } })
    fireEvent.keyDown(input, { key: 'Enter' })
    await waitFor(() => expect(harness.calls.filter(c => c[0] === 'FleetAction').length).toBe(2))
    expect(harness.calls.filter(c => c[0] === 'FleetAction')[1][2]).toBe(JSON.stringify({ name: 'orbit' }))
    // With Room mode off (the reset meta) the button offers to turn it on, and a single click sends.
    act(() => { fire({ type: 'room_meta', gen: 1, reset: true, floor: 0 }) })
    await waitFor(() => expect(screen.getByTestId('room-mode').textContent).toMatch(/^\s*Room mode|Room 模式/))
    fireEvent.click(screen.getByTestId('room-mode'))
    await waitFor(() => expect(harness.calls.filter(c => c[0] === 'FleetAction').length).toBe(3))
    expect(harness.calls.filter(c => c[0] === 'FleetAction')[2][2]).toBe(JSON.stringify({ on: true }))
  })

  it('sends the translated catch-up prompts', async () => {
    harness.roster = roster(homeRow)
    render(<FleetShell />)
    await waitFor(() => expect(screen.getByTestId('layout-stub')).toBeTruthy())
    act(() => { fire(replayDone); fire(homeSpawn); fire(aliceSpawn); fire(bobSpawn) })
    await waitFor(() => expect(screen.getByTestId('room-view')).toBeTruthy())
    // Alice's row: the per-agent prompt; the Room digest prompt rides along for the Room's catch-up.
    // (The row's buttons in order: open, catch-up, close - the title is translated by the provider.)
    fireEvent.click(screen.getByTestId('room-agent-alice').querySelectorAll('button')[1])
    await waitFor(() => expect(harness.calls.some(c => c[0] === 'FleetCatchUp')).toBe(true))
    const call = harness.calls.find(c => c[0] === 'FleetCatchUp')!
    expect(call[1]).toBe('alice')
    expect(String(call[2])).toMatch(/progress|进展|進度/)
    expect(String(call[3])).toMatch(/Summarize|进展摘要|進度摘要/)
  })
})
