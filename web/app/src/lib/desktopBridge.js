// Single adapter for the Wails desktop shell. All access to the native bridge —
// the injected window.__DEVX_DESKTOP config, the window.go.main.Host bindings,
// and the devx:desktop:* DOM event names the host dispatches — goes through
// here so the rest of the SPA never reaches into globals directly. Every helper
// is a no-op (or returns null) in a plain browser, so callers don't need their
// own "are we in the desktop app?" guards.

// Event names the native host dispatches as window CustomEvents. Kept in lockstep
// with the Go dispatcher in desktop/main.go (dispatchDroppedFiles).
export const DESKTOP_EVENTS = {
  fileDrop: 'devx:desktop:filedrop',
  fileDropRejected: 'devx:desktop:filedrop-rejected',
}

// A dialog that takes files itself claims pastes and the host's file events while it is
// open, so they do not also go to the session behind it. Listener order cannot
// decide this: a capturing listener does not run first for events dispatched
// on window. claimFiles returns a function that ends the claim.
let fileClaims = 0
export function claimFiles() {
  fileClaims++
  return () => { fileClaims-- }
}
export const filesClaimed = () => fileClaims > 0

// isDesktop reports whether the SPA is running inside the Wails shell.
export function isDesktop() {
  return typeof window !== 'undefined' && !!window.__DEVX_DESKTOP
}

// desktopConfig returns the injected { terminalBase, terminalToken } config, or
// null in a browser. The terminal iframe uses it to connect directly to the
// private loopback origin.
export function desktopConfig() {
  return (typeof window !== 'undefined' && window.__DEVX_DESKTOP) || null
}

function host() {
  return (typeof window !== 'undefined' && window.go?.main?.Host) || null
}

// clipboardImage asks the native host for the current clipboard image as base64,
// or null if there is no host binding or no image. WKWebView often omits
// clipboard images from the DOM paste event, so the desktop paste path calls
// this instead.
export async function clipboardImage() {
  const binding = host()?.ClipboardImage
  if (typeof binding !== 'function') return null
  const data = await binding()
  return data || null
}

// fileFromBase64 turns a { name, type, data } payload from the host into a File.
export function fileFromBase64({ name, type, data }) {
  const bytes = Uint8Array.from(atob(data), c => c.charCodeAt(0))
  return new File([bytes], name || 'image.png', { type: type || 'image/png' })
}

// clipboardImageFile is the clipboard image as a File, or null. A file copied
// in Finder keeps its own format, so the type comes from the bytes.
export async function clipboardImageFile() {
  const data = await clipboardImage()
  if (!data) return null
  const type = data.startsWith('/9j/') ? 'jpeg' : data.startsWith('R0lGOD') ? 'gif' : data.startsWith('UklGR') ? 'webp' : 'png'
  return fileFromBase64({ name: `clipboard.${type}`, type: `image/${type}`, data })
}

// uploadImage sends an image to the native host, which uploads it in-process to
// the private loopback server and returns the saved path. This bypasses the
// Wails asset-server proxy because WKWebView drops the body of POST requests
// issued from the WebView, so a multipart fetch upload arrives empty and the
// server rejects it. Returns the parsed { path } response, or null if there is
// no host binding (plain browser), letting callers fall back to fetch.
export async function uploadImage({ name, session, data }) {
  const binding = host()?.UploadImage
  if (typeof binding !== 'function') return null
  // The server sniffs magic bytes for the MIME type, so no client type is sent.
  const res = await binding(name || 'image.png', session || '', data)
  return JSON.parse(res)
}

// openExternal opens a URL in the user's default browser via the host. Returns
// true if it handled the open (desktop), false in a browser so the caller can
// fall back to default link behaviour. onError runs if the native call rejects.
export function openExternal(url, onError) {
  const binding = host()?.OpenExternal
  if (typeof binding !== 'function') return false
  binding(url).catch((err) => onError?.(err))
  return true
}

// openArtifact opens an artifact file with the OS default app via the host.
// Returns a promise in desktop, or null in a browser so the caller can fall
// back to opening the artifact URL in a new tab.
export function openArtifact(session, id) {
  const binding = host()?.OpenArtifact
  if (typeof binding !== 'function') return null
  return binding(session, id)
}

// downloadArtifact shows a native Save dialog and copies the artifact there.
// WKWebView does not handle downloads, so the desktop app needs this path.
// Resolves to the saved path ('' if the user cancelled), or returns null in a
// browser so the caller falls back to a normal link download.
export function downloadArtifact(session, id) {
  const binding = host()?.DownloadArtifact
  if (typeof binding !== 'function') return null
  return binding(session, id)
}

// openChatFile / downloadChatFile are the native Open and Download for a local
// file linked in a chat reply. The host re-checks the path against the chat's
// allowed folders. They return null in a browser.
export function openChatFile(file) {
  const binding = host()?.OpenChatFile
  if (typeof binding !== 'function' || !file) return null
  return binding(file.session, Number(file.window), file.instance, file.path)
}
export function downloadChatFile(file) {
  const binding = host()?.DownloadChatFile
  if (typeof binding !== 'function' || !file) return null
  return binding(file.session, Number(file.window), file.instance, file.path)
}

// notify shows a native OS notification via the host. Returns true if handled
// (desktop), false in a browser so the caller can fall back to a Web/in-app
// notification. onError runs if the native call rejects.
export function notify(title, body, onError) {
  const binding = host()?.Notify
  if (typeof binding !== 'function') return false
  binding(title, body).catch(() => onError?.())
  return true
}

// Awaitable variant for artifact actions, which surface native failures inline.
export function openExternalResult(url) {
  const binding = host()?.OpenExternal
  return typeof binding === 'function' ? Promise.resolve().then(() => binding(url)) : null
}
