// portal moves a node to the end of <body>, so a dialog still shows when the
// component that opened it is hidden (the sidebar, on a phone).
export function portal(node) {
  document.body.appendChild(node)
  return { destroy() { node.remove() } }
}
