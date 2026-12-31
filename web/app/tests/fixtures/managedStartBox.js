// Opens the New Session box as the managed-worker page does, with a stand-in
// worker. window.__managedStarted is the prompt of a confirmed start.
import { mount } from 'svelte'
import NewSessionModal from '../../src/lib/NewSessionModal.svelte'

export function openManagedStartBox() {
  mount(NewSessionModal, {
    target: document.body,
    props: {
      managedStart: {
        label: id => id,
        branchFor: () => 'fix-layout',
        projects: async () => ({ mac: { projects: ['devx'], catalog: { pi: { models: [], default: '' }, agy: { models: [] } } } }),
        prepare: async (worker, project) => ({ id: 'w1', name: 'fix-layout', worker, project, full: { layout: 'x', windows: [], commands: [] }, cancel() {}, launch() {} }),
      },
    },
    events: { started: e => { window.__managedStarted = e.detail.prompt } },
  })
}
