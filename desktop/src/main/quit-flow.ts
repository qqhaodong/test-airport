export interface BeforeQuitDependencies {
  isQuitConfirmed: () => boolean
  setQuitConfirmed: (confirmed: boolean) => void
  hasTray: () => boolean
  hasActiveOrUnknownRun: () => Promise<boolean>
  requestTrayQuit: () => Promise<void>
  stopEngine: () => Promise<void>
  reportStopFailure: (error: unknown) => Promise<boolean>
  onQuit: () => void
}

export interface BeforeQuitApp {
  on: (
    event: 'before-quit',
    listener: (event: { preventDefault: () => void }) => void,
  ) => unknown
}

export function registerBeforeQuitListener(
  app: BeforeQuitApp,
  attemptQuit: () => Promise<void>,
): void {
  app.on('before-quit', (event) => {
    event.preventDefault()
    void attemptQuit()
  })
}

export function createBeforeQuitHandler(dependencies: BeforeQuitDependencies): () => Promise<void> {
  let inFlight = false
  let completed = false

  const attempt = async (): Promise<void> => {
    if (inFlight || completed) return
    inFlight = true
    let retry = false

    try {
      if (!dependencies.isQuitConfirmed() && dependencies.hasTray()) {
        if (await dependencies.hasActiveOrUnknownRun()) {
          await dependencies.requestTrayQuit()
          if (!dependencies.isQuitConfirmed()) return
        }
      }
      await dependencies.stopEngine()
      completed = true
      dependencies.onQuit()
    } catch (error) {
      dependencies.setQuitConfirmed(false)
      retry = await dependencies.reportStopFailure(error)
    } finally {
      inFlight = false
    }

    if (retry) {
      dependencies.setQuitConfirmed(false)
      await attempt()
    }
  }

  return attempt
}
