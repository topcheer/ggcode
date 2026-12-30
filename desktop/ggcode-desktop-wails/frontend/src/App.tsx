import React from 'react'
import './App.css'
import { FleetShell } from './components/FleetShell'
import { ErrorBoundary } from './components/ErrorBoundary'

// FleetShell decides between the Room landing view (peer-agents US7) and the
// single-instance Layout; without a fleet it is the Layout exactly as before.
export function App() {
  return (
    <ErrorBoundary>
      <FleetShell />
    </ErrorBoundary>
  )
}
