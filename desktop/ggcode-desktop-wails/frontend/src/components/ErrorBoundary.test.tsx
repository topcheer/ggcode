// @vitest-environment jsdom
// A render error anywhere below the root must show a recoverable error screen
// instead of unmounting the whole tree (which left a blank WebView).
import { describe, it, expect, vi, afterEach } from 'vitest'
import { render, fireEvent, screen, cleanup } from '@testing-library/react'
import { ErrorBoundary } from './ErrorBoundary'

function Bomb({ explode }: { explode: boolean }) {
  if (explode) throw new Error('boom from child')
  return <div>child ok</div>
}

// vitest globals are off in this project, so RTL's auto-cleanup never runs.
afterEach(() => { cleanup(); vi.restoreAllMocks() })

describe('ErrorBoundary', () => {
  it('renders children when nothing throws', () => {
    render(<ErrorBoundary><Bomb explode={false} /></ErrorBoundary>)
    expect(screen.getByText('child ok')).toBeTruthy()
  })

  it('shows the error screen with the message and lets the user retry', () => {
    const quiet = vi.spyOn(console, 'error').mockImplementation(() => {})
    let explode = true
    const { rerender } = render(<ErrorBoundary><Bomb explode={explode} /></ErrorBoundary>)
    expect(screen.getByText(/界面渲染出错/)).toBeTruthy()
    // message appears in the summary line and again inside the stack dump
    expect(screen.getAllByText(/boom from child/).length).toBeGreaterThan(0)

    explode = false
    rerender(<ErrorBoundary><Bomb explode={explode} /></ErrorBoundary>)
    fireEvent.click(screen.getByText(/重试 \/ Retry/))
    expect(screen.getByText('child ok')).toBeTruthy()
    expect(quiet).toHaveBeenCalled()
  })
})
