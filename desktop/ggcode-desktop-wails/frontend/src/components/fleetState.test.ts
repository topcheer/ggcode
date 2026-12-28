// @vitest-environment jsdom
import { describe, it, expect } from 'vitest'
import type { FleetAgent, FleetFrame } from '../types'
import {
  applyFleetFrame, defaultView, emptyFleetState, errorText, mentionsHuman, nonRoomAgents, roomLanding, setAgents, setError, sortAgents, workspaceLabel,
} from './fleetState'

const agent = (over: Partial<FleetAgent>): FleetAgent => ({
  name: 'x', role: 'dev', status: 'idle', isRoom: false, unread: 0, approvals: 0, canClose: true, ...over,
})

const spawn = (name: string, over: Partial<FleetFrame> = {}): FleetFrame => ({ type: 'agent_spawn', agent: name, role: 'dev', workspace: '/ws/' + name, ...over })

describe('fleetState reducer', () => {
  it('keeps the roster room · host first whatever order the frames arrive in', () => {
    let s = emptyFleetState
    s = applyFleetFrame(s, spawn('alice'))
    s = applyFleetFrame(s, spawn('bob', { workspace: '/host/.ggcode/worktrees/bob' }))
    s = applyFleetFrame(s, spawn('home', { home: true, workspace: '/host' }))
    s = applyFleetFrame(s, spawn('room', { role: 'room', workspace: '/host' }))
    expect(s.agents.map(a => a.name)).toEqual(['room', 'home', 'alice', 'bob'])
    expect(s.agents[0].isRoom).toBe(true)
    expect(s.agents[0].canClose).toBe(false)
    expect(s.agents[1].home).toBe(true)
    expect(s.agents[1].canClose).toBe(false)
    expect(s.agents[2].canClose).toBe(true)
    expect(s.agents[2].workspace).toBe('/ws/alice')
    expect(s.active).toBe(true)
  })

  it('setAgents sorts an initial roster the same way', () => {
    const s = setAgents(emptyFleetState, [agent({ name: 'alice', workspace: '/a' }), agent({ name: 'home', home: true, canClose: false }), agent({ name: 'room', role: 'room', isRoom: true, canClose: false })])
    expect(s.agents.map(a => a.name)).toEqual(['room', 'home', 'alice'])
    expect(sortAgents([agent({ name: 'zed' }), agent({ name: 'amy' })]).map(a => a.name)).toEqual(['zed', 'amy']) // spawn order kept
  })

  // P0-2: the roster alone (FleetAgents, before any frame) says a fleet is
  // present - the Room button and the landing rule must not wait for the first
  // live frame, which flipped the view mid-chat.
  it('setAgents marks the fleet present with a roster and lands on the Room with two workers, no frame needed', () => {
    const roster = [agent({ name: 'home', home: true, canClose: false }), agent({ name: 'alice' }), agent({ name: 'bob' })]
    const s = setAgents(emptyFleetState, roster)
    expect(s.active).toBe(true)
    expect(roomLanding(s)).toBe(true)
    expect(defaultView(s)).toBe('room')
    // An empty roster does not by itself retire a fleet that frames announced.
    const kept = setAgents({ ...s, active: true }, [])
    expect(kept.active).toBe(true)
    expect(kept.agents).toEqual([])
    expect(setAgents(emptyFleetState, []).active).toBe(false)
  })

  // P0-2 / P1-5: a replay (the mount, a workspace switch) opens with
  // fleet_reset - the previous Room's stream, roster, rings and Board go, so
  // two Rooms whose cursors both start at 1 never merge; `replay` says frames
  // follow and the done frame ends that.
  it('fleet_reset clears the previous Room and fleet_replay_done ends the replay', () => {
    let s = applyFleetFrame(emptyFleetState, spawn('home', { home: true }))
    s = applyFleetFrame(s, spawn('alice'))
    s = applyFleetFrame(s, { type: 'room_post', agent: 'alice', cursor: 1, at: '2026-12-27T10:00:00Z', kind: 'post', text: 'from the old Room' })
    s = applyFleetFrame(s, { type: 'agent_text', agent: 'alice', cursor: 7, kind: 'text', text: 'ring item' })
    s = applyFleetFrame(s, { type: 'board_update', reason: 'replay', plans: [{ id: '1', subject: 'Add login', state: 'active', rev: 1, coordinator: 'alice', acceptance: 'human', tasks: {} }] })
    s = applyFleetFrame(s, { type: 'fleet_focus', agent: 'alice' })
    s = applyFleetFrame(s, { type: 'fleet_replay_done', cursor: 'room=1' })
    s = setError(s, 'fleet: unknown action')
    expect(s.messages).toHaveLength(1)
    expect(s.texts.alice).toHaveLength(1)
    s = applyFleetFrame(s, { type: 'fleet_reset', replay: true })
    // A replay is announced: the fleet is present (the shell keeps its Room), nothing of the old one is.
    expect(s).toEqual({ ...emptyFleetState, active: true, replaying: true })
    expect(roomLanding(s)).toBe(false) // ...and with no roster yet, nothing lands on it until the done frame
    // The new Room's cursor 1 is a different message, not a duplicate.
    s = applyFleetFrame(s, { type: 'room_post', agent: 'bob', cursor: 1, at: '2026-12-28T09:00:00Z', kind: 'post', text: 'from the new Room' })
    expect(s.messages.map(m => m.text)).toEqual(['from the new Room'])
    s = applyFleetFrame(s, { type: 'fleet_replay_done', cursor: 'room=1' })
    expect(s.active).toBe(true)
    expect(s.replaying).toBe(false)
    expect(s.cursor).toBe('room=1')
    // Without a fleet only the reset comes (nothing follows): the view is
    // cleared and the fleet is gone.
    s = applyFleetFrame(s, { type: 'fleet_reset' })
    expect(s).toEqual(emptyFleetState)
    expect(roomLanding(s)).toBe(false)
  })

  // P2: an idle agent's status frame carries no inflight (omitempty) - the
  // header must not keep showing the tool of the turn that ended.
  it('clears a stale inflight when the status frame carries none', () => {
    let s = applyFleetFrame(emptyFleetState, spawn('home', { home: true }))
    s = applyFleetFrame(s, { type: 'agent_status', agent: 'home', status: 'working', inflight: 'read_file', unread: 0, approvals: 0 })
    expect(s.agents[0].inflight).toBe('read_file')
    s = applyFleetFrame(s, { type: 'agent_status', agent: 'home', status: 'idle', unread: 0, approvals: 0 })
    expect(s.agents[0].inflight).toBe('')
    expect(s.agents[0].status).toBe('idle')
  })

  it('updates status, tool, unread and approvals from agent_status and keeps the identity', () => {
    let s = applyFleetFrame(emptyFleetState, spawn('alice', { model: 'glm-5', workspace: '/ws/alice' }))
    s = applyFleetFrame(s, { type: 'agent_status', agent: 'alice', status: 'working', inflight: 'read_file', unread: 2, approvals: 1 })
    const a = s.agents[0]
    expect(a.status).toBe('working')
    expect(a.inflight).toBe('read_file')
    expect(a.unread).toBe(2)
    expect(a.approvals).toBe(1)
    expect(a.model).toBe('glm-5')
    expect(a.workspace).toBe('/ws/alice')
    // A status frame without model/workspace must not blank them (omitempty on the wire).
    s = applyFleetFrame(s, { type: 'agent_status', agent: 'alice', status: 'idle', unread: 0, approvals: 0 })
    expect(s.agents[0].model).toBe('glm-5')
    expect(s.agents[0].workspace).toBe('/ws/alice')
    expect(s.agents[0].status).toBe('idle')
  })

  it('removes a closed agent and its ring', () => {
    let s = applyFleetFrame(emptyFleetState, spawn('alice'))
    s = applyFleetFrame(s, { type: 'agent_text', agent: 'alice', cursor: 3, kind: 'text', text: 'hi' })
    expect(s.texts.alice).toHaveLength(1)
    s = applyFleetFrame(s, { type: 'agent_status', agent: 'alice', status: 'closed' })
    expect(s.agents).toHaveLength(0)
    expect(s.texts.alice).toBeUndefined()
  })

  it('appends Room messages by cursor and drops duplicates', () => {
    let s = emptyFleetState
    s = applyFleetFrame(s, { type: 'room_post', agent: 'alice', cursor: 1, at: '2026-12-27T10:00:00Z', kind: 'post', text: 'first', mentions: ['human'] })
    s = applyFleetFrame(s, { type: 'room_post', agent: 'alice', cursor: 1, at: '2026-12-27T10:00:00Z', kind: 'post', text: 'first' })
    s = applyFleetFrame(s, { type: 'room_post', agent: 'system', cursor: 2, kind: 'notice', text: 'alice 加入' })
    expect(s.messages.map(m => m.id)).toEqual([1, 2])
    expect(s.messages[0]).toMatchObject({ from: 'alice', kind: 'post', text: 'first', mentions: ['human'] })
    expect(s.messages[1].kind).toBe('notice')
  })

  it('room_meta: the name and the mode land; the reset drops the old stream up to its floor, a moved generation from a replay wipes it', () => {
    let s = applyFleetFrame(emptyFleetState, { type: 'room_meta', gen: 0 })
    expect(s.room).toEqual({ name: '', on: false, gen: 0 })
    expect(s.active).toBe(false) // a frame alone never makes a fleet present
    s = applyFleetFrame(s, { type: 'room_meta', gen: 0, name: 'nova', on: true })
    expect(s.room).toEqual({ name: 'nova', on: true, gen: 0 })
    s = applyFleetFrame(s, { type: 'room_post', agent: 'human', cursor: 1, at: '2026-12-27T10:00:00Z', kind: 'post', text: 'before' })
    s = applyFleetFrame(s, { type: 'room_post', agent: 'system', cursor: 3, at: '2026-12-27T10:00:01Z', from: 'system', kind: 'notice', text: 'Room closed' }) // reached the app before the reset
    s = applyFleetFrame(s, { type: 'room_meta', gen: 1, reset: true, floor: 2 })
    expect(s.messages.map(m => m.id)).toEqual([3])
    expect(s.room).toEqual({ name: '', on: false, gen: 1 })
    s = applyFleetFrame(s, { type: 'room_post', agent: 'human', cursor: 4, at: '2026-12-27T10:00:02Z', kind: 'post', text: 'later' })
    s = applyFleetFrame(s, { type: 'room_meta', gen: 2 }) // a replay after the Room was closed while the app was offline
    expect(s.messages).toEqual([])
    expect(s.room.gen).toBe(2)
  })

  it('ignores unknown frame types and malformed frames', () => {
    const s = applyFleetFrame(emptyFleetState, spawn('alice'))
    expect(applyFleetFrame(s, { type: 'teleport' })).toBe(s)
    expect(applyFleetFrame(s, { type: 42 } as unknown as FleetFrame)).toBe(s)
    expect(applyFleetFrame(s, null as unknown as FleetFrame)).toBe(s)
  })

  it('keeps a per-agent text ring deduped by sequence', () => {
    let s = emptyFleetState
    s = applyFleetFrame(s, { type: 'agent_text', agent: 'alice', cursor: 1, kind: 'text', text: 'a' })
    s = applyFleetFrame(s, { type: 'agent_text', agent: 'alice', cursor: 1, kind: 'text', text: 'a' })
    s = applyFleetFrame(s, { type: 'agent_text', agent: 'alice', cursor: 2, kind: 'tool_call', tool: 'bash', text: '{}' })
    s = applyFleetFrame(s, { type: 'agent_text', agent: 'bob', cursor: 1, kind: 'text', text: 'b' })
    expect(s.texts.alice.map(t => t.seq)).toEqual([1, 2])
    expect(s.texts.alice[1].tool).toBe('bash')
    expect(s.texts.bob).toHaveLength(1)
  })

  it('applies the landing rule: Room with two workers, single view with one', () => {
    let s = emptyFleetState
    expect(roomLanding(s)).toBe(false)
    expect(defaultView(s)).toBe('single')
    s = applyFleetFrame(s, { type: 'fleet_replay_done', cursor: 'room=0' })
    s = applyFleetFrame(s, spawn('home', { home: true }))
    s = applyFleetFrame(s, spawn('room', { role: 'room' }))
    expect(s.active).toBe(true)
    expect(s.cursor).toBe('room=0')
    expect(nonRoomAgents(s.agents).map(a => a.name)).toEqual(['home'])
    expect(roomLanding(s)).toBe(false) // the Room agent alone does not make the Room the landing view
    expect(defaultView(s)).toBe('single')
    s = applyFleetFrame(s, spawn('alice'))
    expect(roomLanding(s)).toBe(true)
    expect(defaultView(s)).toBe('room')
  })

  it('lands on the Room when Room mode is on, even with the home agent and the host only', () => {
    // /room turned the mode on: the human asked for the Room (as the terminal
    // and the browser land on it); /room close returns to the single view.
    let s = applyFleetFrame(emptyFleetState, { type: 'fleet_replay_done', cursor: 'room=0' })
    s = applyFleetFrame(s, spawn('home', { home: true }))
    s = applyFleetFrame(s, spawn('room', { role: 'room' }))
    s = applyFleetFrame(s, { type: 'room_meta', gen: 1, on: true })
    expect(roomLanding(s)).toBe(true)
    expect(defaultView(s)).toBe('room')
    s = applyFleetFrame(s, { type: 'room_meta', gen: 2, on: false, reset: true })
    expect(roomLanding(s)).toBe(false)
    expect(defaultView(s)).toBe('single')
  })

  it('tracks the focus and the board digest', () => {
    let s = applyFleetFrame(emptyFleetState, { type: 'fleet_focus', agent: 'alice' })
    expect(s.focus).toBe('alice')
    s = applyFleetFrame(s, { type: 'fleet_focus', agent: '' })
    expect(s.focus).toBe('')
    s = applyFleetFrame(s, { type: 'board_update', reason: 'replay', plans: [{ id: '1', subject: 'Add login', state: 'active', rev: 2, coordinator: 'alice', acceptance: 'human', tasks: { delivered: 1 } }] })
    expect(s.board[0].subject).toBe('Add login')
  })

  it('helpers', () => {
    expect(mentionsHuman('@human please')).toBe(true)
    expect(mentionsHuman('mail@example.com')).toBe(false)
    expect(mentionsHuman('@alice hi')).toBe(false)
    expect(workspaceLabel('/a/b/c/d')).toBe('…/c/d')
    expect(workspaceLabel('/a')).toBe('/a')
    expect(errorText(new Error('fleet: unknown action "teleport"'))).toBe('fleet: unknown action "teleport"')
    expect(errorText('plain')).toBe('plain')
    expect(errorText(null)).toBe('')
  })
})
