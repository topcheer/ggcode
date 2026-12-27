// useFleet - the React binding of the desktop fleet (peer-agents US7): the
// frame subscription, the roster load, the replay on demand (the startup
// replay ran before this subscription; a workspace switch needs it again),
// the full Board and the actions the Room view, the Board tab and the agent
// panels call. Every action's error text (an unknown action, a stale plan rev)
// lands in state.error for the Room to show - except a spawn's: the dialog
// keeps that one inline (useFleet.spawnError).

import { useCallback, useEffect, useReducer, useRef, useState } from 'react'
import { EventsOn } from '../../wailsjs/runtime/runtime'
import * as App from '../../wailsjs/go/main/App'
import type { FleetAgent, FleetBoardAction, FleetCapabilities, FleetFrame, FleetPlan, FleetSpawnRequest } from '../types'
import { useTranslation } from '../i18n'
import {
  FLEET_FRAME_EVENT, FLEET_RESET_FRAME, applyFleetFrame, errorText, emptyFleetState, roomLanding, setAgents, setError,
  type FleetState, type FleetView,
} from '../components/fleetState'

type Action =
  | { type: 'frame'; frame: FleetFrame }
  | { type: 'agents'; agents: FleetAgent[] }
  | { type: 'error'; error: string | null }

function reducer(state: FleetState, action: Action): FleetState {
  switch (action.type) {
    case 'frame':
      return applyFleetFrame(state, action.frame)
    case 'agents':
      return setAgents(state, action.agents)
    case 'error':
      return setError(state, action.error)
    default:
      return state
  }
}

/** Until FleetCapabilities answers the dialog assumes today's behaviour (a spawn can be tried). */
const defaultCapabilities: FleetCapabilities = { canSpawn: true }

export interface FleetController {
  state: FleetState
  /** The full plans behind the Board tab (FleetBoard), refreshed on board_update. */
  plans: FleetPlan[]
  /** What the shell renders: the single-instance UI, the Room, the Board or an agent panel. */
  view: FleetView
  /** The agent whose panel is open (view === 'agent'). */
  openAgentName: string
  /** What the desktop host can do; canSpawn false: the spawn dialog says so and refuses Submit. */
  capabilities: FleetCapabilities
  openAgent: (name: string) => Promise<void>
  back: () => Promise<void>
  showRoom: () => void
  showBoard: () => void
  /** Leave the Room for the single-instance UI (only meaningful while it is not the landing view). */
  showSingle: () => void
  post: (text: string, agent?: string) => Promise<void>
  /** Returns the agent or null; a refusal's text goes to spawnError (the dialog shows it). */
  spawn: (req: FleetSpawnRequest) => Promise<FleetAgent | null>
  /** The last spawn's error text - the dialog's, never the Room's error bar. */
  spawnError: string | null
  clearSpawnError: () => void
  /** force cancels a working agent (the UI sends it on the second click). */
  close: (name: string, force?: boolean) => Promise<void>
  catchUp: (agent?: string) => Promise<void>
  boardAction: (act: FleetBoardAction) => Promise<void>
  clearError: () => void
  /** Dispatch an action by its wire name (the WebUI contract); unknown names are errors. */
  fleetAction: (action: string, payload: Record<string, unknown>) => Promise<string>
}

/** Runs fn and records its error text instead of throwing to the UI. */
async function guarded<T>(onError: (e: string | null) => void, fn: () => Promise<T>): Promise<T | undefined> {
  try {
    return await fn()
  } catch (e) {
    onError(errorText(e))
    return undefined
  }
}

export function useFleet(): FleetController {
  const [state, dispatch] = useReducer(reducer, emptyFleetState)
  const [plans, setPlans] = useState<FleetPlan[]>([])
  const [view, setView] = useState<FleetView>('single')
  const [openAgentName, setOpenAgentName] = useState('')
  const [capabilities, setCapabilities] = useState<FleetCapabilities>(defaultCapabilities)
  const [spawnError, setSpawnError] = useState<string | null>(null)
  const { t } = useTranslation()

  // Mount: subscribe first (a replay's frames need a listener), then pull the
  // roster (a fleet may exist before any frame does - with two or more
  // workers that alone lands on the Room) and the host's capabilities, and
  // ask for the replay: startup's ran before this subscription, and it opens
  // with fleet_reset, so a Room left over from a previous mount never merges
  // into this one.
  useEffect(() => {
    let cancelled = false
    const off = EventsOn(FLEET_FRAME_EVENT, (frame: FleetFrame) => {
      if (frame?.type === FLEET_RESET_FRAME) {
        // The open panel's agent belongs to the Room that goes.
        setOpenAgentName('')
        setView(v => (v === 'agent' ? 'single' : v))
      }
      dispatch({ type: 'frame', frame })
    })
    const offWorkspace = EventsOn('workspace:changed', () => { App.FleetReplay().catch(() => {}) })
    App.FleetAgents().then((agents: FleetAgent[]) => {
      if (!cancelled && Array.isArray(agents)) dispatch({ type: 'agents', agents })
    }).catch(() => {})
    App.FleetCapabilities().then((caps: FleetCapabilities) => {
      if (!cancelled && caps && typeof caps === 'object') setCapabilities({ canSpawn: caps.canSpawn !== false })
    }).catch(() => {})
    App.FleetReplay().catch(() => {})
    return () => {
      cancelled = true
      if (typeof off === 'function') off()
      if (typeof offWorkspace === 'function') offWorkspace()
    }
  }, [])

  // The full Board behind the digest frames.
  const boardRev = state.board.map(p => `${p.id}:${p.rev}`).join(',')
  useEffect(() => {
    if (!state.active) return
    App.FleetBoard().then((p: FleetPlan[]) => { if (Array.isArray(p)) setPlans(p) }).catch(() => {})
  }, [state.active, boardRev])

  // The landing rule follows the roster, but only when it flips: with two or
  // more workers the Room becomes home, with one the single-instance UI. An
  // explicit view (a panel, the Board) is never overridden by a roster update,
  // and while a replay streams in the roster is only half there - the done
  // frame re-evaluates, so the view never flips to single between the reset
  // and the spawns of the same Room.
  const landing = roomLanding(state)
  const prevLanding = useRef(landing)
  useEffect(() => {
    if (prevLanding.current === landing) return
    if (state.replaying) return
    prevLanding.current = landing
    setView(v => (v === 'agent' ? v : landing ? 'room' : 'single'))
  }, [landing, state.replaying])

  const fail = useCallback((e: string | null) => dispatch({ type: 'error', error: e }), [])

  const openAgent = useCallback(async (name: string) => {
    await guarded(fail, async () => {
      await App.FleetOpenAgent(name)
      setOpenAgentName(name)
      setView('agent')
    })
  }, [fail])

  const back = useCallback(async () => {
    await guarded(fail, async () => {
      await App.FleetBack()
      setOpenAgentName('')
      setView('room')
    })
  }, [fail])

  const showRoom = useCallback(() => {
    setOpenAgentName('')
    setView('room')
  }, [])

  const showBoard = useCallback(() => {
    setOpenAgentName('')
    setView('board')
  }, [])

  const showSingle = useCallback(() => {
    setOpenAgentName('')
    setView('single')
  }, [])

  const post = useCallback(async (text: string, agent?: string) => {
    await guarded(fail, () => App.FleetPost(text, agent ?? ''))
  }, [fail])

  // A refused spawn ("cannot build another agent's runtime yet") is the
  // dialog's error, shown where the form is - not the Room's sticky error bar.
  const spawn = useCallback(async (req: FleetSpawnRequest) => {
    setSpawnError(null)
    try {
      return (await App.FleetSpawn(req)) ?? null
    } catch (e) {
      setSpawnError(errorText(e))
      return null
    }
  }, [])

  const clearSpawnError = useCallback(() => setSpawnError(null), [])

  // force cancels a working agent's run; the UI sends it only on the second
  // click (the first arms).
  const close = useCallback(async (name: string, force = false) => {
    await guarded(fail, async () => {
      await App.FleetClose(name, force)
      if (openAgentName === name) {
        setOpenAgentName('')
        setView('room')
      }
    })
  }, [fail, openAgentName])

  // The catch-up copy is translated here; the Go side keeps English defaults.
  const catchUp = useCallback(async (agent?: string) => {
    await guarded(fail, () => App.FleetCatchUp(agent ?? '', t('room.catchUpPrompt'), t('room.catchUpRoomPrompt')))
  }, [fail, t])

  const boardAction = useCallback(async (act: FleetBoardAction) => {
    const plans = await guarded(fail, () => App.FleetBoardAction(act))
    if (Array.isArray(plans)) setPlans(plans)
  }, [fail])

  const fleetAction = useCallback(async (action: string, payload: Record<string, unknown>) => {
    const reply = await guarded(fail, () => App.FleetAction(action, JSON.stringify(payload ?? {})))
    return reply ?? ''
  }, [fail])

  const clearError = useCallback(() => dispatch({ type: 'error', error: null }), [])

  return {
    state, plans, view, openAgentName, capabilities, spawnError,
    openAgent, back, showRoom, showBoard, showSingle, post, spawn, clearSpawnError, close, catchUp, boardAction, clearError, fleetAction,
  }
}
