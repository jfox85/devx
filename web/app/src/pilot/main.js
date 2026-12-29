import { mount } from 'svelte'
import '../app.css'
import Pilot from './Pilot.svelte'
mount(Pilot, {target: document.getElementById('app')})
if ('serviceWorker' in navigator) navigator.serviceWorker.register('/pilot/sw.js').catch(() => {})
