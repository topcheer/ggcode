// useFleet - the React binding of the desktop fleet (peer-agents US7): the
// frame subscription, the roster load, the full Board and the actions the
// Room view, the Board tab and the agent panels call. Every action's error
// text (an unknown action, a refused spawn, a stale plan rev) lands in
// state.error for the UI to show.

import { useCallback, useEffect, useReducer, useRef, useState } from 'react'
import { EventsOn } from '../../wailsjs/runtime/runtime'
import * as App from '../../wailsjs/go/main/App'
import type { FleetAgent, FleetBoardAction, FleetFrame, FleetPlan, FleetSpawnRequest } from '../types'
import {
  FLEET_FRAME_EVENT, applyFleetFrame, errorText, emptyFleetState, roomLanding, setAgents, setError,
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

export interface FleetController {
  state: FleetState
  /** The full plans behind the Board tab (FleetBoard), refreshed on board_update. */
  plans: FleetPlan[]
  /** What the shell renders: the single-instance UI, the Room, the Board or an agent panel. */
  view: FleetView
  /** The agent whose panel is open (view === 'agent'). */
  openAgentName: string
  openAgent: (name: string) => Promise<void>
  back: () => Promise<void>
  showRoom: () => void
  showBoard: () => void
  /** Leave the Room for the single-instance UI (only meaningful while it is not the landing view). */
  showSingle: () => void
  post: (text: string, agent?: string) => Promise<void>
  spawn: (req: FleetSpawnRequest) => Promise<FleetAgent | null>
  close: (name: string) => Promise<void>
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

  // The roster may exist before any frame does (a fleet of one); the frames
  // keep it current afterwards.
  useEffect(() => {
    let cancelled = false
    App.FleetAgents().then((agents: FleetAgent[]) => {
      if (!cancelled && Array.isArray(agents)) dispatch({ type: 'agents', agents })
    }).catch(() => {})
    const off = EventsOn(FLEET_FRAME_EVENT, (frame: FleetFrame) => {
      dispatch({ type: 'frame', frame })
    })
    return () => {
      cancelled = true
      if (typeof off === 'function') off()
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
  // explicit view (a panel, the Board) is never overridden by a roster update.
  const landing = roomLanding(state)
  const prevLanding = useRef(landing)
  useEffect(() => {
    if (prevLanding.current === landing) return
    prevLanding.current = landing
    setView(v => (v === 'agent' ? v : landing ? 'room' : 'single'))
  }, [landing])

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

  const spawn = useCallback(async (req: FleetSpawnRequest) => {
    const info = await guarded(fail, () => App.FleetSpawn(req))
    return info ?? null
  }, [fail])

  const close = useCallback(async (name: string) => {
    await guarded(fail, async () => {
      await App.FleetClose(name)
      if (openAgentName === name) {
        setOpenAgentName('')
        setView('room')
      }
    })
  }, [fail, openAgentName])

  const catchUp = useCallback(async (agent?: string) => {
    await guarded(fail, () => App.FleetCatchUp(agent ?? ''))
  }, [fail])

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
    state, plans, view, openAgentName,
    openAgent, back, showRoom, showBoard, showSingle, post, spawn, close, catchUp, boardAction, clearError, fleetAction,
  }
}
