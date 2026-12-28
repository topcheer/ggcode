// FleetShell - what the desktop app shows (peer-agents US7 / US3): the Room
// as the landing view when the workspace's fleet has two or more workers
// (stream + agents list, Board as a tab), an agent panel (the home agent's is
// the single-instance desktop UI, under a "← Room" header) when one is open,
// and the single-instance UI untouched when no fleet is present. Alt+R toggles
// the Room, Alt+B the Board.

import React, { useCallback, useEffect, useMemo, useState } from 'react'
import { AlertTriangle } from 'lucide-react'
import { I18nProvider, detectSystemLocale, useTranslation, type Locale } from '../i18n'
import * as App from '../../wailsjs/go/main/App'
import type { FleetAgent } from '../types'
import { useFleet } from '../hooks/useFleet'
import { roomLanding } from './fleetState'
import { Layout } from './Layout'
import { RoomView, AgentPanelHeader, type RoomTab } from './RoomView'
import { BoardView } from './BoardView'
import { SpawnDialog } from './SpawnDialog'
import { AgentPanel } from './AgentPanel'
import { TopDragBar } from './TopDragBar'

function FleetErrorBar({ error, onDismiss }: { error: string; onDismiss: () => void }) {
  const { t } = useTranslation()
  return (
    <div role="alert" data-testid="fleet-error" style={{ position: 'fixed', top: 36, left: '50%', transform: 'translateX(-50%)', zIndex: 'var(--z-toast, 1200)', display: 'flex', alignItems: 'center', gap: 8, padding: '6px 12px', borderRadius: 'var(--radius-md, 8px)', background: 'var(--color-surface)', border: '1px solid var(--color-error)', color: 'var(--color-error)', fontSize: 12, boxShadow: 'var(--shadow-md)' }}>
      <AlertTriangle size={13} />
      <span>{error}</span>
      <button onClick={onDismiss} style={{ border: 'none', background: 'transparent', color: 'inherit', cursor: 'pointer', fontSize: 11 }}>{t('room.dismiss')}</button>
    </div>
  )
}

function FleetShellInner() {
  const fleet = useFleet()
  const { t } = useTranslation()
  const [spawnOpen, setSpawnOpen] = useState(false)
  // A working agent is closed on the second click within 5 s: the first only
  // arms (the row / panel says so); an idle one closes at once.
  const [armedClose, setArmedClose] = useState('')
  useEffect(() => {
    if (!armedClose) return
    const id = setTimeout(() => setArmedClose(''), 5000)
    return () => clearTimeout(id)
  }, [armedClose])
  const requestClose = useCallback((name: string, working: boolean) => {
    if (!working) {
      setArmedClose('')
      void fleet.close(name, false)
      return
    }
    if (armedClose === name) {
      setArmedClose('')
      void fleet.close(name, true)
      return
    }
    setArmedClose(name)
  }, [armedClose, fleet])
  const { state, view, plans, capabilities } = fleet
  const active = state.active
  const canSpawn = capabilities.canSpawn
  const hostWorkspace = useMemo(() => state.agents.find(a => a.home)?.workspace ?? '', [state.agents])
  const openAgent: FleetAgent | undefined = state.agents.find(a => a.name === fleet.openAgentName)
  const roomTab: RoomTab = view === 'board' ? 'board' : 'room'
  const landing = roomLanding(state)

  // Alt+R: back to the Room from a panel, the Room from the single view, and
    // back to the single view when the Room is not the landing view; Alt+B:
    // the Board (US3 / US4). Only while a fleet is present. The physical key
  // (e.code) decides: on macOS Option+R is the glyph "®" in e.key, which
  // killed the shortcut there; e.key stays for keyboards that report no code.
  useEffect(() => {
    if (!active) return
    const handler = (e: KeyboardEvent) => {
      if (!e.altKey || e.metaKey || e.ctrlKey) return
      // Typing in a field stays typing (on macOS Option+R is the glyph "®").
      const target = e.target as HTMLElement | null
      if (target && (target.tagName === 'INPUT' || target.tagName === 'TEXTAREA' || target.isContentEditable)) return
      const k = e.code === 'KeyR' || e.code === 'KeyB' ? e.code.slice(3).toLowerCase() : e.key.toLowerCase()
      if (k === 'r') {
        e.preventDefault()
        if (view === 'agent') void fleet.back()
        else if (view === 'room' && !landing) fleet.showSingle()
        else fleet.showRoom()
      } else if (k === 'b') {
        e.preventDefault()
        fleet.showBoard()
      }
    }
    window.addEventListener('keydown', handler)
    return () => window.removeEventListener('keydown', handler)
  }, [active, view, landing, fleet])

  const spawn = useCallback(async (req: Parameters<typeof fleet.spawn>[0]) => {
    const agent = await fleet.spawn(req)
    if (agent) {
      await fleet.openAgent(agent.name)
    }
    return agent
  }, [fleet])

  // No fleet (onboarding, a workspace without a Room): today's desktop, untouched.
  if (!active || view === 'single') {
    return (
      <>
        <Layout onOpenRoom={active ? fleet.showRoom : undefined} />
        {active && state.error && <FleetErrorBar error={state.error} onDismiss={fleet.clearError} />}
        <SpawnDialog open={spawnOpen} agents={state.agents} hostWorkspace={hostWorkspace} canSpawn={canSpawn} onClose={() => setSpawnOpen(false)} onSpawn={spawn} error={fleet.spawnError} onDismissError={fleet.clearSpawnError} />
      </>
    )
  }

  if (view === 'agent' && openAgent) {
    if (openAgent.home) {
      // The home agent's panel is the single-instance desktop UI.
      return (
        <div style={{ display: 'flex', flexDirection: 'column', width: '100%', height: '100%' }} data-testid="home-agent-panel">
          <TopDragBar subtitle={openAgent.name} />
          <AgentPanelHeader agent={openAgent} onBack={() => { void fleet.back() }} />
          <div style={{ flex: 1, minHeight: 0, display: 'flex', flexDirection: 'column' }}>
            <Layout hideDragBar />
          </div>
          {state.error && <FleetErrorBar error={state.error} onDismiss={fleet.clearError} />}
        </div>
      )
    }
    return (
      <div style={{ display: 'flex', flexDirection: 'column', width: '100%', height: '100%' }}>
        <TopDragBar subtitle={`${openAgent.name} · ${openAgent.role}`} />
        <AgentPanel
          agent={openAgent}
          items={state.texts[openAgent.name] ?? []}
          onBack={() => { void fleet.back() }}
          onSend={text => { void fleet.post(text, openAgent.name) }}
          onClose={() => { void requestClose(openAgent.name, openAgent.status === 'working') }}
          closeArmed={armedClose === openAgent.name}
          onCatchUp={() => { void fleet.catchUp(openAgent.name) }}
        />
        {state.error && <FleetErrorBar error={state.error} onDismiss={fleet.clearError} />}
      </div>
    )
  }

  // The Room (landing) with the Board as its second tab.
  return (
    <>
      <RoomView
        agents={state.agents}
        messages={state.messages}
        tab={roomTab}
        onTab={tab => (tab === 'board' ? fleet.showBoard() : fleet.showRoom())}
        onOpenAgent={name => { void fleet.openAgent(name) }}
        onCloseAgent={name => { void requestClose(name, (state.agents.find(a => a.name === name)?.status ?? '') === 'working') }}
        closeArmed={armedClose}
        onSpawn={() => setSpawnOpen(true)}
        canSpawn={canSpawn}
        onCatchUp={agent => { void fleet.catchUp(agent) }}
        onPost={text => { void fleet.post(text) }}
        onCommand={async text => {
          // The host runs the command (/room on the fleet, the rest on the
          // home runtime); open_home asks for the home chat, where the
          // answer or dialog appears.
          const home = state.agents.find(a => a.home) ?? state.agents[0]
          try {
            const reply = await fleet.fleetAction('command', { text })
            const parsed = JSON.parse(reply) as { result?: { open_home?: boolean } }
            if (parsed?.result?.open_home && home) void fleet.openAgent(home.name)
          } catch {
            /* the error frame reaches state.error */
          }
        }}
        onOpenHome={() => {
          const home = state.agents.find(a => a.home) ?? state.agents[0]
          if (home) void fleet.openAgent(home.name)
        }}
        room={state.room}
        onRoomMode={on => { void fleet.fleetAction('room_mode', { on }) }}
        onRenameRoom={name => { void fleet.fleetAction('room_mode', { name }) }}
        board={<BoardView plans={plans} agents={state.agents} onAction={fleet.boardAction} />}
        workspace={hostWorkspace}
        error={state.error}
        onDismissError={fleet.clearError}
      />
      <SpawnDialog open={spawnOpen} agents={state.agents} hostWorkspace={hostWorkspace} canSpawn={canSpawn} onClose={() => setSpawnOpen(false)} onSpawn={spawn} error={fleet.spawnError} onDismissError={fleet.clearSpawnError} />
    </>
  )
}

export function FleetShell() {
  const initialFromOS = useMemo(() => detectSystemLocale(), [])
  const handleLocaleChange = useCallback(async (locale: Locale) => {
    try {
      await App.UpdateConfig({ language: locale })
    } catch {
    }
  }, [])
  return (
    <I18nProvider initialLocale={initialFromOS} onLocaleChange={handleLocaleChange}>
      <FleetShellInner />
    </I18nProvider>
  )
}
