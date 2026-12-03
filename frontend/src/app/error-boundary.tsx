import { Component, type ReactNode } from 'react'
export class ErrorBoundary extends Component<{ children: ReactNode }, { failed: boolean }> {
  state = { failed: false }
  static getDerivedStateFromError() {
    return { failed: true }
  }
  render() {
    if (!this.state.failed) return this.props.children
    return (
      <main className="shell">
        <div className="card" role="alert">
          <h1>Не удалось открыть страницу</h1>
          <p>Обновите страницу и попробуйте ещё раз.</p>
          <button onClick={() => window.location.reload()}>Обновить</button>
        </div>
      </main>
    )
  }
}
