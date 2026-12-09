export function generateRequestId(): string {
  const bytes = crypto.getRandomValues(new Uint8Array(16))
  const binary = String.fromCharCode(...bytes)
  return btoa(binary).replace(/\+/g, '-').replace(/\//g, '_').replace(/=+$/, '')
}
