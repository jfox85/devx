#!/usr/bin/env node
// DevX web Chat for Antigravity (agy). Runs in the session's agent pane in
// place of the agy TUI: it owns one `agy acp` process (Agent Client Protocol,
// JSON-RPC over stdio) and serves the same authenticated unix-socket API as
// the Pi chat bridge (bridge.mjs), so DevX's Go proxy and the web ChatView
// work unchanged. Only one writer owns the conversation: pressing `t` hands
// it to the agy TUI (devx agy chat runs `agy --conversation <id>`), and the
// chat resumes the same conversation when the TUI exits.
import { createServer } from 'node:http';
import { spawn } from 'node:child_process';
import { randomUUID, randomBytes, timingSafeEqual, createHash } from 'node:crypto';
import { mkdirSync, writeFileSync, renameSync, readFileSync, readdirSync, lstatSync, chmodSync, unlinkSync, rmdirSync } from 'node:fs';
import { join } from 'node:path';
import { createInterface } from 'node:readline';
import { pathToFileURL } from 'node:url';

const MAX_MESSAGE_TEXT = 64 * 1024;
const MAX_TOOL_TEXT = 8192;
const MAX_MESSAGES = 200;
const MAX_SNAPSHOT = 3 * 1024 * 1024;
const MAX_QUEUE_ITEMS = 50;
const MAX_QUEUE_TEXT = 512 * 1024;
const MAX_QUEUE_BYTES = 8 * 1024 * 1024;
const IMAGE_TYPES = ['image/png', 'image/jpeg', 'image/gif', 'image/webp'];
export const HANDOFF_EXIT = 10;

function boundedText(text, limit) {
  const bytes = Buffer.from(text);
  if (bytes.length <= limit) return null;
  let end = limit;
  while (end > 0 && (bytes[end] & 0xc0) === 0x80) end--;
  return bytes.subarray(0, end).toString('utf8');
}
function boundMessage(m) {
  const text = boundedText(m.text, m.role === 'tool' ? MAX_TOOL_TEXT : MAX_MESSAGE_TEXT);
  if (text === null) return { ...m };
  // agy's quota line comes last, so it would be cut off with the rest.
  const end = m.role === 'assistant' ? m.text.trimEnd().split('\n').at(-1).trim() : '';
  return { ...m, text, truncated: true, ...(QUOTA_LINE.test(end) ? { error_message: end } : {}) };
}
function fitMessages(object, limit = MAX_SNAPSHOT) {
  const messages = object.messages;
  let bytes = Buffer.byteLength(JSON.stringify({ ...object, messages: [], truncated: true })), first = messages.length;
  for (let i = messages.length - 1; i >= 0; i--) {
    const added = Buffer.byteLength(JSON.stringify(messages[i])) + 1;
    if (bytes + added > limit) break;
    bytes += added; first = i;
  }
  if (first > 0) { object.messages = messages.slice(first); object.truncated = true; }
}
function atomic(path, value) {
  const temp = `${path}.${randomUUID()}.tmp`;
  try { writeFileSync(temp, JSON.stringify(value), { mode: 0o600, flag: 'wx' }); renameSync(temp, path); } finally { try { unlinkSync(temp); } catch {} }
}
const textOfContent = c => c?.type === 'text' ? c.text ?? '' : c?.type === 'resource_link' ? (c.uri ?? '') : c?.type === 'image' ? '[Image]' : '';
function toolOutput(update) {
  const parts = (update.content ?? []).map(item => item?.type === 'content' ? textOfContent(item.content) : item?.type === 'diff' ? `Edited ${item.path ?? 'file'}` : '').filter(Boolean);
  if (parts.length) return parts.join('\n');
  const raw = update.rawOutput;
  if (typeof raw === 'string') return raw;
  if (raw && typeof raw.output === 'string') return raw.output;
  return '';
}
function fingerprint(c) {
  return createHash('sha256').update(JSON.stringify([c.action, c.text ?? '', c.run_id ?? '', c.prompt_id ?? '', c.value ?? null, c.provider ?? '', c.model_id ?? '', c.delivery ?? '', c.queue_id ?? '', c.expected_version ?? null, (c.images ?? []).map(i => [i?.mimeType, i?.data]), (c.attachments ?? []).map(f => [f?.name, f?.mimeType, f?.text])])).digest('hex');
}
function promptContent(c, allowImages) {
  if (typeof c.text !== 'string' || Buffer.byteLength(c.text) > 65536) throw new Error('Message text must be at most 64 KiB');
  const images = c.images ?? [], attachments = c.attachments ?? [];
  if (!Array.isArray(images) || images.length > 4 || !Array.isArray(attachments) || attachments.length > 4) throw new Error('At most 4 images and 4 text attachments are allowed');
  let text = c.text, totalText = 0;
  for (const file of attachments) {
    if (typeof file?.name !== 'string' || !file.name || Buffer.byteLength(file.name) > 128 || /[\\/\x00-\x1f]/.test(file.name) || !['text/plain', 'text/markdown', 'application/json'].includes(file.mimeType) || typeof file.text !== 'string' || Buffer.byteLength(file.text) > 65536) throw new Error('Invalid named text attachment');
    totalText += Buffer.byteLength(file.text); if (totalText > 128 * 1024) throw new Error('Text attachments exceed 128 KiB');
    text += `\n\n[User-provided attached file: ${file.name}; ${file.mimeType}]\n${file.text}\n[End attached file: ${file.name}]`;
  }
  const out = [{ type: 'text', text }];
  for (const image of images) {
    if (!allowImages) throw new Error('Antigravity does not accept images here');
    if (image?.type !== 'image' || !IMAGE_TYPES.includes(image.mimeType) || typeof image.data !== 'string' || image.data.length > 1400000 || !/^[A-Za-z0-9+/]*={0,2}$/.test(image.data)) throw new Error('Invalid raster image attachment');
    out.push({ type: 'image', mimeType: image.mimeType, data: image.data });
  }
  if (!text.trim() && !images.length) throw new Error('Add a message or attachment');
  return { prompt: out, display: text };
}

// agy ends a reply with this line when its quota ran out, and calls that a
// normal end of the turn.
const QUOTA_LINE = /^⚠\S*\s+[\w-]+ quota reached\. .*\bResets in \d[\dhms]*\.$/;
const QUOTA_ERROR = /quota|usage limit|session limit|RESOURCE_EXHAUSTED|rate.?limit|model_cooldown/i;

function checkQueueLimits(items) {
  if (items.length > MAX_QUEUE_ITEMS || items.reduce((n, item) => n + Buffer.byteLength(item.text), 0) > MAX_QUEUE_TEXT || Buffer.byteLength(JSON.stringify(items)) > MAX_QUEUE_BYTES) throw new Error('The queue is full (50 messages, 512 KiB of text, or 8 MiB with attachments)');
}

// Newline-delimited JSON-RPC 2.0 peer over a child process's stdio.
export class AcpConnection {
  constructor(child, { onNotification, onRequest, onExit }) {
    this.child = child; this.nextId = 0; this.pending = new Map(); this.closed = false;
    let buffer = '';
    child.stdout.setEncoding('utf8');
    child.stdout.on('data', chunk => {
      buffer += chunk;
      let index;
      while ((index = buffer.indexOf('\n')) >= 0) {
        const line = buffer.slice(0, index); buffer = buffer.slice(index + 1);
        if (!line.trim()) continue;
        let message; try { message = JSON.parse(line); } catch { continue; }
        if (message.id != null && !message.method) {
          const waiter = this.pending.get(message.id); if (!waiter) continue;
          this.pending.delete(message.id);
          if (message.error) waiter.reject(Object.assign(new Error(message.error.message ?? 'ACP error'), { code: message.error.code }));
          else waiter.resolve(message.result ?? {});
        } else if (message.method && message.id != null) {
          Promise.resolve().then(() => onRequest(message.method, message.params ?? {}, message.id))
            .then(result => this.write({ jsonrpc: '2.0', id: message.id, result: result ?? {} }))
            .catch(error => this.write({ jsonrpc: '2.0', id: message.id, error: { code: error?.code ?? -32601, message: String(error?.message ?? 'Not supported') } }));
        } else if (message.method) onNotification(message.method, message.params ?? {});
      }
    });
    child.on('exit', (code, signal) => {
      this.closed = true;
      for (const waiter of this.pending.values()) waiter.reject(new Error('Antigravity exited'));
      this.pending.clear();
      onExit?.(code, signal);
    });
    child.stdin.on('error', () => {});
  }
  write(message) { if (!this.closed) this.child.stdin.write(JSON.stringify(message) + '\n'); }
  request(method, params) {
    const id = ++this.nextId;
    return new Promise((resolve, reject) => { this.pending.set(id, { resolve, reject }); this.write({ jsonrpc: '2.0', id, method, params }); });
  }
  respond(id, result) { this.write({ jsonrpc: '2.0', id, result }); }
  notify(method, params) { this.write({ jsonrpc: '2.0', method, params }); }
}

export class AcpChat {
  constructor({ instance, onRunEnd = () => {}, onChange = () => {}, log = () => {}, onPermissionChange = () => {}, modelMemory = { read: () => '', write: () => {} }, queueMemory = { read: () => [], write: () => {} } }) {
    this.modelMemory = modelMemory; this.chosenModel = '';
    // Messages waiting for the current turn to end, oldest first. An item
    // leaves the saved queue before it is sent, so it is never sent twice.
    this.queueMemory = queueMemory; this.followups = []; this.queuePaused = false; this.quotaPaused = false; this.queueError = ''; this.closed = false;
    this.openPrompts = 0; // session/prompt requests agy has not answered yet
    this.onRunEnd = onRunEnd; this.managed = null; // managed: () => ({agent_id, lease}) for a DevX-managed agent
    this.instance = instance; this.onChange = onChange; this.log = log; this.onPermissionChange = onPermissionChange; this.permissionShown = false;
    this.revision = 0; this._waiters = new Set(); this.historyGeneration = 0; this.messages = []; this.seq = 0;
    this.sessionId = null; this.runId = null; this.activity = null; this.waiting = null; this.permission = null;
    this.receipts = new Map(); this.tools = new Map(); this.catalogRevision = 0; this.cancelledRun = null; this.permissions = []; this.controlPending = null; this.commands = []; this.models = []; this.currentModel = ''; this.modes = []; this.currentMode = '';
    this.title = ''; this.usage = null; this.agentVersion = ''; this.promptImages = false; this.replaying = false;
    // Images the user sent from the chat, by message id, for previews. agy
    // does not replay image content on load, so only this run's sends show.
    this.sentImages = new Map();
  }
  attach(acp) { this.acp = acp; }
  _notifyWaiters() {
    if (!this._waiters?.size) return;
    const waiters = [...this._waiters];
    this._waiters.clear();
    for (const wake of waiters) wake();
  }
  closeWaiters() { this._notifyWaiters(); }
  waitForChange(since, timeoutMs, req) {
    if (this.revision !== since || this.closed) return Promise.resolve();
    return new Promise((resolve) => {
      let settled = false;
      const done = () => {
        if (settled) return;
        settled = true;
        clearTimeout(timer);
        this._waiters.delete(done);
        req?.off?.('close', done);
        resolve();
      };
      const timer = setTimeout(done, timeoutMs);
      timer.unref?.();
      this._waiters.add(done);
      req?.once?.('close', done);
    });
  }
  changed() { this.revision++; this._notifyWaiters(); this.onChange(); }
  applySession(result) {
    const models = result?.models;
    if (models?.availableModels) this.models = models.availableModels.filter(m => typeof m?.modelId === 'string').map(m => ({ id: m.modelId, name: String(m.name ?? m.modelId).slice(0, 256) }));
    if (typeof models?.currentModelId === 'string') this.currentModel = models.currentModelId;
    const modes = result?.modes;
    if (modes?.availableModes) this.modes = modes.availableModes.filter(m => typeof m?.id === 'string').map(m => ({ id: m.id, name: String(m.name ?? m.id), description: String(m.description ?? '') }));
    if (typeof modes?.currentModeId === 'string') this.currentMode = modes.currentModeId;
  }
  async setModel(id) {
    await this.acp.request('session/set_model', { sessionId: this.sessionId, modelId: id });
    this.currentModel = id;
    this.rememberModel(id);
  }
  rememberModel(id) {
    this.chosenModel = id;
    try { this.modelMemory.write(this.sessionId, id); } catch (error) { this.log(`Could not remember the model: ${error.message}`); }
  }
  // agy reopens a conversation on its default model, not the one it was on,
  // so put back the model chosen here. model, picked for the session's first
  // launch, wins over that.
  async restoreModel(model) {
    const wanted = model || this.modelMemory.read(this.sessionId);
    if (!wanted) return;
    // Already on it, but only because it is agy's default today: keep it.
    if (wanted === this.currentModel) return this.rememberModel(wanted);
    try {
      if (!this.models.some(m => m.id === wanted)) throw new Error('Antigravity no longer offers it');
      await this.setModel(wanted);
    } catch (error) {
      const text = `Could not switch to ${wanted}: ${error.message}. This chat is on ${this.currentModel || "Antigravity's default model"}.`;
      this.log(text);
      this.push({ id: `a:${++this.seq}`, role: 'assistant', text, error: true, notice: true, timestamp: new Date().toISOString() });
    }
  }
  async start({ cwd, conversation, continueLatest, model }) {
    const init = await this.acp.request('initialize', { protocolVersion: 1, clientCapabilities: { fs: { readTextFile: false, writeTextFile: false }, terminal: false }, clientInfo: { name: 'devx', version: '1' } });
    this.agentVersion = String(init?.agentInfo?.version ?? '');
    this.promptImages = !!init?.agentCapabilities?.promptCapabilities?.image;
    const canLoad = !!init?.agentCapabilities?.loadSession;
    let target = conversation;
    if (!target && continueLatest && canLoad) {
      try {
        const list = await this.acp.request('session/list', { cwd });
        const latest = (list?.sessions ?? []).filter(s => typeof s?.sessionId === 'string').sort((a, b) => String(b.updatedAt ?? '').localeCompare(String(a.updatedAt ?? '')))[0];
        if (latest) { target = latest.sessionId; this.title = String(latest.title ?? ''); }
      } catch (error) { this.log(`Could not list conversations: ${error.message}`); }
    }
    let loaded = false;
    if (target && canLoad) {
      this.sessionId = target; this.replaying = true;
      try { this.applySession(await this.acp.request('session/load', { sessionId: target, cwd, mcpServers: [] })); loaded = true; }
      catch (error) { this.log(`Could not reopen conversation ${target}: ${error.message}. Starting a new one.`); this.messages = []; }
      finally { this.replaying = false; for (const m of this.messages) m.streaming = false; }
    }
    if (!loaded) {
      const created = await this.acp.request('session/new', { cwd, mcpServers: [] });
      this.sessionId = created.sessionId; this.applySession(created);
    }
    if (!/^[A-Za-z0-9_-]{1,128}$/.test(this.sessionId ?? '')) throw new Error('Antigravity returned an unusable conversation id');
    await this.restoreModel(model);
    this.restoreQueue();
    this.changed();
  }
  // Messages left by an earlier run of this chat come back paused: the owner
  // decides whether they still make sense.
  restoreQueue() {
    try { this.followups = this.queueMemory.read(this.sessionId); }
    catch (error) { this.followups = []; this.queueError = `Saved queued messages could not be read: ${error.message}.`; this.log(this.queueError); }
    this.queuePaused = this.followups.length > 0;
  }
  // Saves the queue, then adopts it; throws and changes nothing if it cannot be saved.
  saveQueue(items) {
    checkQueueLimits(items);
    try { this.queueMemory.write(this.sessionId, items); } catch (error) { throw new Error(`Could not save the queue: ${error.message}`); }
    this.followups = items; this.queueError = '';
    if (!items.length) this.queuePaused = this.quotaPaused = false;
  }
  pauseQueue() { if (this.followups.length) this.queuePaused = true; }
  drainQueue() {
    if (this.closed || this.queuePaused || !this.followups.length || this.runId || this.waiting || this.controlPending) return;
    const [item, ...rest] = this.followups;
    try {
      const content = promptContent({ ...item.command, text: item.text }, this.promptImages);
      this.saveQueue(rest);
      this.deliver(item.id, content);
    } catch (error) { this.queuePaused = true; this.queueError = `The next queued message was not sent: ${error.message}. Edit or remove it, or resume the queue to try again.`; }
  }
  // Stops the queue for good: this process is exiting.
  close() { this.closed = true; this.closeWaiters(); }
  message(id) { return this.messages.find(m => m.id === id); }
  push(message) { this.messages.push(message); return message; }
  appendText(role, id, text) {
    let target = id ? this.message(id) : null;
    const last = this.messages.at(-1);
    // Chunks without a messageId continue the previous message of the same
    // role: live while it streams, and always during a load replay.
    if (!target && !id && last?.role === role && (this.replaying || (role === 'assistant' && last.streaming))) target = last;
    if (!target) target = this.push({ id: id ?? `${role === 'user' ? 'u' : 'a'}:${++this.seq}`, role, text: '', ...(this.replaying ? {} : { timestamp: new Date().toISOString() }), ...(role === 'assistant' && !this.replaying ? { streaming: true } : {}) });
    target.text += text;
  }
  update(update) {
    const kind = update?.sessionUpdate;
    if (kind === 'agent_message_chunk') { this.activity = 'writing'; this.appendText('assistant', update.messageId ? `a:${update.messageId}` : null, textOfContent(update.content)); }
    else if (kind === 'user_message_chunk') { if (this.replaying) this.appendText('user', update.messageId ? `u:${update.messageId}` : null, textOfContent(update.content)); }
    else if (kind === 'agent_thought_chunk') this.activity = 'thinking';
    else if (kind === 'tool_call' || kind === 'tool_call_update') {
      if (typeof update.toolCallId !== 'string') return;
      const id = `tool:${update.toolCallId}`;
      let m = this.message(id);
      if (!m) m = this.push({ id, role: 'tool', name: String(update.name ?? update.kind ?? 'tool'), text: '', ...(this.replaying ? {} : { timestamp: new Date().toISOString() }) });
      // tool_call_update may carry only the fields that changed; keep the rest.
      const t = this.tools.get(id) ?? {};
      if (update.status) t.status = update.status;
      if (update.title) t.title = String(update.title);
      const output = toolOutput(update);
      if (output) t.output = output;
      if (update.rawInput ?? update.args) t.input = update.rawInput ?? update.args;
      this.tools.set(id, t);
      const done = t.status === 'completed' || t.status === 'failed';
      m.text = [t.title, t.output || (!done && t.input ? JSON.stringify(t.input) : '')].filter(Boolean).join('\n');
      m.streaming = !this.replaying && !done;
      m.error = t.status === 'failed';
      if (!this.replaying) this.activity = 'working';
    } else if (kind === 'plan') {
      const entries = (update.entries ?? []).map(e => `${e.status === 'completed' ? '[x]' : '[ ]'} ${e.content ?? ''}`).join('\n');
      if (entries) { const id = `plan:${this.runId ?? 'replay'}`; const m = this.message(id) ?? this.push({ id, role: 'assistant', text: '' }); m.text = `Plan:\n${entries}`; }
    } else if (kind === 'available_commands_update') {
      this.commands = (update.availableCommands ?? []).filter(c => /^[A-Za-z0-9:._-]{1,160}$/.test(c?.name ?? '')).map(c => ({ name: c.name, description: String(c.description ?? '').slice(0, 512) }));
      this.catalogRevision++;
    } else if (kind === 'current_mode_update') { if (typeof update.currentModeId === 'string') { this.currentMode = update.currentModeId; this.catalogRevision++; } }
    else if (kind === 'session_info_update') { if (typeof update.title === 'string') this.title = update.title; }
    else if (kind === 'usage_update') this.usage = { used: update.used, size: update.size };
    else return;
    if (!this.replaying) this.changed();
  }
  // ACP lets the agent ask for several permissions at once (parallel tool
  // calls). Every request needs exactly one reply, so they queue: the chat
  // shows the oldest, and stop or the end of the turn cancels all of them.
  requestPermission(params, respond) {
    // A request still in flight when Stop ran, or outside any turn, is answered cancelled.
    if (params.sessionId !== this.sessionId || !this.runId || this.cancelledRun === this.runId) return respond({ outcome: { outcome: 'cancelled' } });
    const options = (params.options ?? []).filter(o => typeof o?.optionId === 'string');
    const tool = params.toolCall ?? {};
    // Answers come back as labels, so make them unique.
    const labels = [];
    for (const o of options) { const base = String(o.name ?? o.optionId); let label = base; for (let n = 2; labels.includes(label); n++) label = `${base} (${n})`; labels.push(label); }
    const request = { id: randomUUID(), options, labels, respond, title: tool.title ? `Allow: ${tool.title}` : 'Antigravity asks for permission', message: tool.kind ? `${tool.kind} · ${tool.name ?? ''}`.trim() : '' };
    this.permissions.push(request);
    this.showPermission();
    this.changed();
  }
  showPermission() {
    const p = this.permissions[0];
    this.permission = p ?? null;
    this.waiting = p ? { id: p.id, kind: 'select', title: p.title, message: p.message, options: p.labels } : null;
    // agy has no hook for permission prompts, so the bridge reports them to
    // the session's Needs-you flag itself, once per waiting/settled change.
    if (!!p !== this.permissionShown) { this.permissionShown = !!p; try { this.onPermissionChange(this.permissionShown); } catch {} }
  }
  // Answers the shown request; null cancels every pending request.
  settlePermission(outcome) {
    const settled = outcome === null ? this.permissions.splice(0) : this.permissions.splice(0, 1);
    for (const p of settled) { try { p.respond(outcome ?? { outcome: { outcome: 'cancelled' } }); } catch {} }
    this.showPermission();
  }
  snapshot() {
    const visible = this.messages.slice(-MAX_MESSAGES).map(boundMessage);
    const truncated = this.messages.length > MAX_MESSAGES || visible.some(m => m.truncated);
    const snapshot = {
      agent: 'agy', instance: this.instance, session_id: this.sessionId, revision: this.revision,
      state: this.waiting ? 'waiting' : this.runId || this.controlPending ? 'running' : 'idle', run_id: this.runId ?? undefined,
      model: this.currentModel ? `agy/${this.currentModel}` : '', messages: visible,
      ...(this.waiting ? { waiting: { ...this.waiting } } : {}), ...(truncated ? { truncated: true } : {}),
      capabilities: { commands: true, questions: true, queue: true, models: this.models.length > 0, thinking: false, history: true, images: this.promptImages, text_attachments: true, queue_edit: true, runtime_updates: false, subagents: false, image_previews: true },
      history_generation: this.historyGeneration, catalog_revision: this.catalogRevision,
      queued_followups: this.followups.map(({ id, version, text, command }) => ({ id, version, text, status: 'queued', image_count: command.images.length, text_attachment_count: command.attachments.length })),
      queue_paused: this.queuePaused, ...(this.queuePaused && this.quotaPaused ? { queue_paused_by: 'quota' } : {}), ...(this.queueError ? { queue_error: this.queueError } : {}),
    };
    if (snapshot.state !== 'idle') snapshot.activity = this.messages.some(m => m.role === 'tool' && m.streaming) ? 'working' : this.activity ?? 'working';
    if (this.managed) {
      snapshot.read_only = true; snapshot.managed = this.managed();
      for (const key of Object.keys(snapshot.capabilities)) snapshot.capabilities[key] = key === 'history' || key === 'image_previews';
    }
    fitMessages(snapshot);
    const oldest = snapshot.messages[0];
    if (oldest) snapshot.history_cursor = oldest.id;
    snapshot.history_has_more = oldest ? this.messages.findIndex(m => m.id === oldest.id) > 0 : false;
    return snapshot;
  }
  capabilities() {
    const commands = [
      { name: 'mode', description: `Switch agent mode (${this.modes.map(m => m.id).join(', ') || 'default'}). Current: ${this.currentMode || 'default'}`, source: 'devx', native: true, usage: '/mode <id>', argument_hint: '<id>' },
      { name: 'new', description: 'Start a new Antigravity conversation in this worktree', source: 'devx', native: true, usage: '/new' },
      ...this.commands.map(c => ({ name: c.name, description: c.description, source: 'agy', native: true, usage: `/${c.name}` })),
    ];
    return { instance: this.instance, session_id: this.sessionId, ...(this.agentVersion ? { agent_version: `Antigravity ${this.agentVersion}` } : {}), commands, models: this.models.map(m => ({ provider: 'agy', id: m.id, name: m.name, supports_images: this.promptImages })), thinking_levels: [] };
  }
  historyPage({ before, limit = 50 }) {
    if (!Number.isInteger(limit) || limit < 1 || limit > 100) throw new Error('History limit must be 1–100');
    const end = before === undefined ? this.messages.length : this.messages.findIndex(m => m.id === before);
    if (end < 0) throw new Error('History cursor is no longer in this conversation');
    const start = Math.max(0, end - limit);
    const result = { instance: this.instance, session_id: this.sessionId, revision: this.revision, history_generation: this.historyGeneration, messages: this.messages.slice(start, end).map(boundMessage), has_more: start > 0 };
    fitMessages(result, MAX_SNAPSHOT - 512);
    if (result.messages.length) result.before = result.messages[0].id;
    result.has_more = start > 0 || result.messages.length < end - start;
    return result;
  }
  toolOutputs(ids) {
    const wanted = new Set(ids);
    const outputs = {};
    for (const m of this.messages) {
      if (m.role !== 'tool' || !wanted.has(m.id)) continue;
      const bounded = boundMessage(m);
      outputs[m.id] = { text: bounded.text, ...(bounded.truncated ? { truncated: true } : {}), ...(bounded.streaming ? { streaming: true } : {}) };
    }
    return { instance: this.instance, session_id: this.sessionId, history_generation: this.historyGeneration, outputs };
  }
  // Same shape as the Pi bridge's /image reply.
  image(query) {
    const fail = (status, message) => Object.assign(new Error(message), { status });
    if (query.instance !== this.instance || query.session_id !== this.sessionId || query.history_generation !== this.historyGeneration) throw fail(409, 'Antigravity conversation changed');
    const image = this.sentImages.get(query.message_id)?.[query.index];
    if (!image) throw fail(404, 'Image is unavailable');
    return { instance: this.instance, session_id: this.sessionId, history_generation: this.historyGeneration, message_id: query.message_id, index: query.index, mime_type: image.mimeType, data: image.data };
  }
  receipt(id) { return this.receipts.get(id)?.receipt ?? (this.followups.some(i => i.id === id) ? { request_id: id, state: 'accepted' } : undefined); }
  record(c, state, error, result) {
    const receipt = { request_id: c.request_id, state, ...(error ? { error } : {}), ...(result ? { result } : {}) };
    this.receipts.set(c.request_id, { fingerprint: fingerprint(c), receipt });
    if (this.receipts.size > 2000) this.receipts.delete(this.receipts.keys().next().value);
    return receipt;
  }
  // Shows a user message in the conversation and sends it to agy.
  deliver(requestId, { prompt, display }) {
    const images = prompt.filter(part => part.type === 'image');
    const id = `u:${requestId}`;
    this.push({ id, role: 'user', text: display, ...(images.length ? { images: images.map((image, index) => ({ index, mime_type: image.mimeType })) } : {}), timestamp: new Date().toISOString() });
    if (images.length) {
      this.sentImages.set(id, images);
      if (this.sentImages.size > 50) this.sentImages.delete(this.sentImages.keys().next().value);
    }
    this.runPrompt(prompt);
  }
  // A prompt sent while a turn runs steers that turn: agy answers the earlier
  // request at once with end_turn and carries on under the new one. So the run
  // keeps its id and ends only when no request is left open.
  runPrompt(prompt) {
    // The owner went past a held queue, so it is theirs to resume now.
    if (!this.runId) this.quotaPaused = false;
    const runId = this.runId ?? randomUUID();
    this.runId = runId; this.activity = 'working'; this.openPrompts++;
    const note = (text, error = false) => this.push({ id: `a:${++this.seq}`, role: 'assistant', text, error, timestamp: new Date().toISOString() });
    this.acp.request('session/prompt', { sessionId: this.sessionId, prompt }).then(
      result => this.promptEnded(result?.stopReason ?? 'end_turn', note),
      error => this.promptEnded('error', () => note(`Antigravity error: ${error.message}`, true), error.message));
  }
  // Handles one answered prompt in a single step, so two answered together
  // cannot both look like the last one.
  promptEnded(reason, note, error) {
    const last = --this.openPrompts === 0;
    const answer = last ? this.lastAnswer() : ''; // before a note is added below
    // A turn that did not finish normally holds the queue, so waiting
    // messages are not spent on the same failure.
    // Nor are they on a used-up quota: DevX resumes that queue once it is back.
    const quota = reason === 'error' ? QUOTA_ERROR.test(error ?? '') : reason === 'end_turn' && QUOTA_LINE.test(answer.trim().split('\n').at(-1));
    // One that was already paused, or a run the owner stopped, stays theirs.
    if (quota) this.quotaPaused = (!this.queuePaused || this.quotaPaused) && this.followups.length > 0 && this.cancelledRun !== this.runId;
    else if (reason !== 'end_turn' || last) this.quotaPaused = false;
    if (reason !== 'end_turn' || quota) this.pauseQueue();
    if (reason === 'error') note();
    else if (reason === 'cancelled') { if (last) note('[Stopped]'); } // once per run
    else if (reason !== 'end_turn') note(`[Turn ended: ${reason}]`, reason === 'refusal');
    if (last) {
      this.runId = null; this.activity = null;
      for (const m of this.messages) if (m.streaming) m.streaming = false;
      this.settlePermission(null);
      this.onRunEnd({ reason, error, answer });
      this.drainQueue();
    }
    this.changed();
  }
  // agy's latest text since the last user message.
  lastAnswer() {
    for (let i = this.messages.length - 1; i >= 0; i--) {
      const m = this.messages[i];
      if (m.role === 'user') break;
      if (m.role === 'assistant' && m.text && !m.id.startsWith('plan:')) return m.text;
    }
    return '';
  }
  stopRun() {
    if (!this.runId) return;
    this.cancelledRun = this.runId; this.quotaPaused = false;
    this.pauseQueue();
    this.settlePermission(null);
    this.acp.notify('session/cancel', { sessionId: this.sessionId });
  }
  async newConversation(cwd) {
    const chosen = this.chosenModel;
    const created = await this.acp.request('session/new', { cwd, mcpServers: [] });
    if (!/^[A-Za-z0-9_-]{1,128}$/.test(created?.sessionId ?? '')) throw new Error('Antigravity returned an unusable conversation id');
    this.sessionId = created.sessionId; this.applySession(created);
    this.messages = []; this.tools.clear(); this.sentImages.clear(); this.title = ''; this.historyGeneration++; this.catalogRevision++;
    this.chosenModel = ''; this.queueError = '';
    this.changed(); // publish the new conversation id before waiting on agy again
    await this.restoreModel(chosen);
  }
  // Mode, model and /new run as ACP requests; the chat counts as busy until
  // they settle, so a send cannot race a conversation switch.
  control(c, work, done) {
    const receipt = this.record(c, 'unknown');
    this.controlPending = c.request_id;
    work().then(result => { receipt.state = 'accepted'; done?.(receipt, result); }, error => { receipt.state = 'rejected'; receipt.error = String(error?.message ?? error); })
      .finally(() => { if (this.controlPending === c.request_id) this.controlPending = null; this.changed(); });
    this.changed();
    return receipt;
  }
  command(c, { cwd } = {}) {
    const reject = error => ({ request_id: c?.request_id ?? '', state: 'rejected', error });
    if (!c || c.instance !== this.instance || c.session_id !== this.sessionId) return reject('Antigravity connection changed. Reconnect before sending.');
    if (!/^[a-zA-Z0-9_-]{8,80}$/.test(c.request_id ?? '')) return reject('Invalid request id');
    let fp; try { fp = fingerprint(c); } catch { return reject('Invalid command'); }
    const previous = this.receipts.get(c.request_id);
    if (previous) return previous.fingerprint === fp ? previous.receipt : reject('Request id was already used for a different command');
    if (this.managed) return reject('This managed chat is read only. Use its terminal pane to take control.');
    if (this.closed) return reject('Antigravity chat is closing. Nothing was sent.');
    if (this.followups.some(i => i.id === c.request_id)) return reject('Request id already belongs to a queued message');
    const idle = !this.runId && !this.waiting && !this.controlPending;
    const stopping = !!this.runId && this.cancelledRun === this.runId;
    // DevX sends this by itself, for the conversation as it last saw it.
    if (c.after_message !== undefined && (this.messages.findLast(m => !m.notice)?.id !== c.after_message || (c.action === 'send' && this.followups.length))) return reject('The conversation has moved on. Nothing was sent.');
    if (c.after_message !== undefined && c.action === 'queue_resume' && (!idle || !this.quotaPaused || this.queueError)) return reject('The queue is not waiting for a quota. Nothing was sent.');
    try {
      if (c.action === 'send') {
        if (c.delivery !== undefined && !['steer', 'followUp'].includes(c.delivery)) return reject('Invalid delivery mode');
        if (c.text.trimStart().startsWith('/')) return reject('Use the command action for slash commands');
        if (!idle && c.delivery === undefined) return reject('Antigravity is busy. Queue the message, redirect it, or stop it.');
        // A mode, model or conversation switch takes a moment and may change
        // which conversation this would reach.
        if (this.controlPending) return reject('Antigravity is applying a change. Try again in a moment.');
        const content = promptContent(c, this.promptImages);
        // Also queue behind messages held by a turn that just failed or stopped.
        if (c.delivery === 'followUp' && (!idle || this.followups.length)) {
          this.saveQueue([...this.followups, { id: c.request_id, version: 1, text: c.text, command: { images: c.images ?? [], attachments: c.attachments ?? [] } }]);
          if (stopping) this.queuePaused = true; // Stop had nothing to pause yet
        } else {
          if (this.waiting) return reject('Answer the question first, then send your message.');
          if (stopping) return reject('Antigravity is stopping. Try again in a moment.');
          this.deliver(c.request_id, content);
        }
        const receipt = this.record(c, 'accepted'); this.changed(); return receipt;
      }
      if (c.action === 'queue_resume') {
        if (!this.queuePaused) return reject('The queue is not paused');
        if (stopping || this.controlPending) return reject('Antigravity is still stopping or applying a change. Try again in a moment.');
        this.queuePaused = false; this.quotaPaused = false; this.queueError = '';
        this.drainQueue();
        const receipt = this.record(c, 'accepted'); this.changed(); return receipt;
      }
      if (c.action === 'queue_update' || c.action === 'queue_remove') {
        const item = this.followups.find(i => i.id === c.queue_id);
        if (!item || item.version !== c.expected_version) return reject('The queued message changed or has already left the queue.');
        if (c.action === 'queue_remove') this.saveQueue(this.followups.filter(i => i !== item));
        else {
          promptContent({ ...item.command, text: c.text }, this.promptImages);
          if (c.text.trimStart().startsWith('/')) return reject('Queued messages cannot be slash commands');
          this.saveQueue(this.followups.map(i => i === item ? { ...item, text: c.text, version: item.version + 1 } : i));
        }
        const receipt = this.record(c, 'accepted'); this.changed(); return receipt;
      }
      if (c.action === 'stop') {
        if (!c.run_id || c.run_id !== this.runId) return reject('That run has already ended.');
        this.stopRun();
        const receipt = this.record(c, 'accepted'); this.changed(); return receipt;
      }
      if (c.action === 'answer') {
        const p = this.permission;
        if (!p || p.id !== c.prompt_id) return reject('That question has already ended');
        let outcome;
        if (c.value === null) outcome = { outcome: { outcome: 'cancelled' } };
        else { const index = p.labels.indexOf(c.value); if (index < 0) return reject('Choose a listed option'); outcome = { outcome: { outcome: 'selected', optionId: p.options[index].optionId } }; }
        this.settlePermission(outcome);
        const receipt = this.record(c, 'accepted'); this.changed(); return receipt;
      }
      if (c.action === 'set_model') {
        if (!idle) return reject('Wait until Antigravity is idle');
        if (c.provider !== 'agy' || !this.models.some(m => m.id === c.model_id)) return reject('Choose an available Antigravity model');
        return this.control(c, () => this.setModel(c.model_id));
      }
      if (c.action === 'command') {
        const match = /^\/([A-Za-z0-9:._-]{1,160})(?:\s+([\s\S]*))?$/.exec(String(c.text ?? '').trim());
        if (!match) return reject('Invalid slash command');
        const [, name, rawArgs = ''] = match, args = rawArgs.trim();
        if (!idle) return reject('Wait until Antigravity is idle');
        if (name === 'mode') {
          const mode = this.modes.find(m => m.id === args);
          if (!mode) return reject(`Choose a mode: ${this.modes.map(m => m.id).join(', ')}`);
          return this.control(c, () => this.acp.request('session/set_mode', { sessionId: this.sessionId, modeId: mode.id }), receipt => { this.currentMode = mode.id; receipt.result = { text: `Mode: ${mode.name}` }; });
        }
        if (name === 'new') {
          if (this.followups.length) return reject('Send or remove the queued messages before starting a new conversation.');
          return this.control(c, () => this.newConversation(cwd), receipt => { receipt.result = { text: 'Started a new Antigravity conversation.' }; });
        }
        if (!this.commands.some(x => x.name === name)) return reject('This slash command needs the agy terminal or is unknown');
        this.push({ id: `u:${c.request_id}`, role: 'user', text: `/${name}${args ? ' ' + args : ''}`, timestamp: new Date().toISOString() });
        this.runPrompt([{ type: 'text', text: `/${name}${args ? ' ' + args : ''}` }]);
        const receipt = this.record(c, 'accepted', undefined, { text: `Sent /${name} to Antigravity.` }); this.changed(); return receipt;
      }
      if (c.action === 'set_thinking') return reject('Pick a model with the effort you want (Low/Medium/High) instead.');
      return reject('Unsupported command');
    } catch (error) { return reject(String(error?.message ?? error)); }
  }
}

// Remembers each conversation's chosen model in a small file named after it, so
// several chats never overwrite each other's. dir is DevX's own, outside the worktree.
export function fileModelMemory(dir) {
  return {
    read(conversation) {
      try { const { model } = JSON.parse(readFileSync(join(dir, `${conversation}.json`), 'utf8')); return /^[\w.-]{1,128}$/.test(model) ? model : ''; }
      catch { return ''; }
    },
    write(conversation, model) { mkdirSync(dir, { recursive: true, mode: 0o700 }); atomic(join(dir, `${conversation}.json`), { model }); },
  };
}

function processAlive(pid) {
  if (!(pid > 0)) return false;
  try { process.kill(pid, 0); return true; } catch (error) { return error.code !== 'ESRCH'; }
}

// Keeps each conversation's queued messages in a private file named after it,
// so a restart or a trip to the agy terminal UI does not lose them. The newest
// chat to open a conversation owns its file; an older one that is still running
// can no longer change it, so it cannot send or drop the same messages. A file
// that cannot be read is left alone for recovery.
export function fileQueueMemory(dir, instance) {
  const path = conversation => join(dir, `${conversation}.json`);
  let saved = false; // this chat has messages on disk
  // Checking the owner and changing the file must be one step across chats.
  // The lock is a folder holding one file named after its owner's process. It
  // is moved into place whole, and a folder that is not empty can be neither
  // replaced nor removed, so nobody can take or drop a lock they don't hold.
  const locked = (conversation, work) => {
    const lock = join(dir, `${conversation}.lock`), token = `${process.pid}-${randomUUID()}`, stage = join(dir, `${token}.tmp`);
    const drop = (folder, name) => { try { unlinkSync(join(folder, name)); } catch {} try { rmdirSync(folder); } catch {} };
    mkdirSync(stage, { recursive: true, mode: 0o700 });
    try {
      writeFileSync(join(stage, token), '', { mode: 0o600 });
      for (let tries = 0; ; tries++) {
        try { renameSync(stage, lock); break; } catch (error) {
          if (!['ENOTEMPTY', 'EEXIST', 'EPERM', 'EACCES'].includes(error.code)) throw error;
          if (tries >= 50) throw new Error('the saved queue is busy; try again');
        }
        // Clear a lock whose process is gone.
        let names = []; try { names = readdirSync(lock); } catch {}
        for (const name of names) if (!processAlive(Number.parseInt(name, 10))) drop(lock, name);
        if (!names.length) try { rmdirSync(lock); } catch {}
        Atomics.wait(new Int32Array(new SharedArrayBuffer(4)), 0, 0, 20);
      }
    } catch (error) { drop(stage, token); throw error; }
    try { return work(); } finally { drop(lock, token); }
  };
  const load = conversation => {
    try {
      const stat = lstatSync(path(conversation));
      if (!stat.isFile() || stat.size > MAX_QUEUE_BYTES + 1024) throw new Error('not a queue file');
      const doc = JSON.parse(readFileSync(path(conversation), 'utf8'));
      if (!doc || typeof doc !== 'object') throw new Error('not a queue');
      return doc;
    } catch (error) { if (error.code === 'ENOENT') return null; throw new Error(`${path(conversation)} is damaged; move it away to use the queue here`); }
  };
  const store = (conversation, items) => {
    if (items.length) atomic(path(conversation), { instance, items });
    else { try { unlinkSync(path(conversation)); } catch (error) { if (error.code !== 'ENOENT') throw error; } }
    saved = items.length > 0;
  };
  return {
    read: conversation => locked(conversation, () => {
      const doc = load(conversation);
      if (!doc) return [];
      try {
        for (const item of doc.items) {
          if (typeof item.id !== 'string' || !/^[a-zA-Z0-9_-]{8,80}$/.test(item.id) || !Number.isSafeInteger(item.version) || item.version < 1 || !Array.isArray(item.command.images) || !Array.isArray(item.command.attachments) || item.text.trimStart().startsWith('/')) throw new Error('invalid item');
          promptContent({ ...item.command, text: item.text }, true);
        }
        if (new Set(doc.items.map(item => item.id)).size !== doc.items.length) throw new Error('repeated id');
        checkQueueLimits(doc.items);
      } catch { throw new Error(`${path(conversation)} is damaged; move it away to use the queue here`); }
      store(conversation, doc.items);
      return doc.items;
    }),
    write: (conversation, items) => locked(conversation, () => {
      const doc = load(conversation);
      if (doc ? doc.instance !== instance : saved) throw new Error('another chat has this conversation open, or its saved queue is damaged');
      store(conversation, items);
    }),
  };
}

function parseArgs(argv) {
  const out = { agy: 'agy', agyArgs: [], continueLatest: false, conversation: '', handoffFile: '', devx: '', model: '', modelDir: '', queueDir: '', agentBridge: '' };
  for (let i = 0; i < argv.length; i++) {
    const a = argv[i];
    if (a === '--agy') out.agy = argv[++i];
    else if (a === '--agy-arg') out.agyArgs.push(argv[++i]);
    else if (a === '--continue') out.continueLatest = true;
    else if (a === '--conversation') out.conversation = argv[++i];
    else if (a === '--handoff-file') out.handoffFile = argv[++i];
    else if (a === '--devx') out.devx = argv[++i];
    else if (a === '--model') out.model = argv[++i];
    else if (a === '--model-dir') out.modelDir = argv[++i];
    else if (a === '--queue-dir') out.queueDir = argv[++i];
    else if (a === '--agent-bridge') out.agentBridge = argv[++i];
    else throw new Error(`unknown argument ${a}`);
  }
  return out;
}

// Runs DevX's managed-agent bridge (piagent/bridge/devx-bridge.ts), written
// for Pi's extension API, on top of an agy chat. It is the same code Pi
// agents use, so the task queue, leases, results, cancellation and recovery
// behave the same. Only what that bridge calls is provided here.
export function hostAgentBridge(chat, bridge, { say = () => {}, editorText = () => '' } = {}) {
  const handlers = {}, commands = {};
  const emit = (name, event = {}) => { let out; for (const fn of handlers[name] ?? []) out = fn(event, ctx) ?? out; return out; };
  let status = '', steps = 0;
  const modelOf = id => ({ provider: 'agy', id });
  const ctx = {
    hasUI: true, mode: 'agy',
    get model() { return chat.currentModel ? modelOf(chat.currentModel) : undefined; },
    get needsHuman() { return chat.waiting ? [chat.waiting.title, chat.waiting.message].filter(Boolean).join(' · ') : ''; },
    isIdle: () => !chat.runId && !chat.waiting && !chat.controlPending,
    hasPendingMessages: () => false,
    abort: () => chat.stopRun(),
    sessionManager: { getSessionId: () => chat.sessionId, getSessionFile: () => '' },
    modelRegistry: { find: (provider, id) => provider === 'agy' && chat.models.some(m => m.id === id) ? modelOf(id) : undefined },
    ui: {
      getEditorText: editorText, setEditorText: text => say(`Not sent: ${text}`), notify: text => say(text),
      setStatus: (_key, text) => { if (text !== status) { status = text; say(text); } },
    },
  };
  const send = (text, source) => {
    if (emit('input', { source, text })?.action === 'handled') return false;
    // agy runs text that starts with "/" as a command; a prompt never is one.
    const prompt = text.trimStart().startsWith('/') ? `Message: ${text}` : text;
    chat.deliver(randomUUID(), promptContent({ text: prompt }, false));
    chat.changed();
    return true;
  };
  bridge({
    on: (name, fn) => { (handlers[name] ??= []).push(fn); },
    registerCommand: (name, command) => { commands[name] = command; },
    sendUserMessage: text => { send(text, 'extension'); },
    setModel: async model => { await chat.setModel(model.id); emit('model_select', { model, source: 'devx' }); return true; },
  });
  chat.onRunEnd = ({ reason, error, answer }) => {
    const stopReason = reason === 'cancelled' ? 'aborted' : reason === 'error' || reason === 'refusal' ? 'error' : reason;
    steps = 0;
    emit('agent_end', { messages: [{ role: 'assistant', content: [{ type: 'text', text: answer }], stopReason, ...(stopReason === 'error' ? { errorMessage: error ?? `Antigravity ended the turn: ${reason}` } : {}) }] });
    emit('agent_settled', { aborted: stopReason === 'aborted' });
  };
  return {
    start: () => emit('session_start'),
    stop: () => emit('session_shutdown'),
    // Each new tool call ends one step of the turn, for mid-task progress.
    progress: () => {
      if (!chat.runId) return;
      const tools = chat.messages.slice(chat.messages.findLastIndex(m => m.role === 'user') + 1).filter(m => m.role === 'tool');
      if (tools.length <= steps) return;
      steps = tools.length;
      emit('turn_end', { message: { role: 'assistant', content: [{ type: 'text', text: chat.lastAnswer() }, { type: 'toolCall', name: tools.at(-1).name }] } });
    },
    // A line a person typed in the pane.
    line: async text => {
      const value = text.trim();
      if (!value) return;
      const command = commands[value.slice(1)];
      if (value.startsWith('/') && command) return command.handler('', ctx);
      if (value === '/stop') { if (commands['devx-takeover']) await commands['devx-takeover'].handler('', ctx); return chat.stopRun(); }
      if (chat.permission) {
        const option = chat.permission.options[Number(value) - 1];
        if (!/^\d+$/.test(value) || !option) return say('Type the number of one of the options, or /stop.');
        chat.settlePermission({ outcome: { outcome: 'selected', optionId: option.optionId } });
        return chat.changed();
      }
      if (value.startsWith('/')) return say('Commands here: /stop, /devx-takeover, /devx-release, /devx-status');
      if (chat.controlPending || (chat.runId && chat.cancelledRun === chat.runId)) return say('Antigravity is stopping or applying a change. Try again in a moment.');
      send(text, 'interactive');
    },
  };
}

export async function main(argv = process.argv.slice(2), env = process.env) {
  const options = parseArgs(argv);
  const dir = env.DEVX_PI_CHAT_DIR, pane = env.TMUX_PANE, worktree = env.DEVX_PI_CHAT_WORKTREE;
  if (!dir || !/^%\d+$/.test(pane ?? '') || !worktree) throw new Error('run devx agy chat inside a DevX tmux pane');
  const cwd = worktree;
  const say = line => process.stdout.write(`${line}\n`);
  const instance = randomUUID(), token = randomBytes(32).toString('hex');
  const socket = `/tmp/devx-pi-chat-${randomBytes(16).toString('hex')}.sock`;
  const registry = join(dir, `${pane.slice(1)}.json`);
  let server, host, exiting = false;
  // Permission prompts set the session's Needs-you flag through the same
  // command agy's lifecycle hooks run. Best effort: a failure only loses the flag.
  // Hook runs are chained so a quick answer's "settled" can never finish
  // before the "waiting" it follows and leave a stale flag behind.
  let hookChain = Promise.resolve();
  const runHook = event => new Promise(resolve => {
    try {
      const hook = spawn(options.devx, ['agy', 'hook'], { cwd, env, stdio: ['pipe', 'ignore', 'ignore'] });
      const timer = setTimeout(() => { try { hook.kill(); } catch {} }, 10000);
      hook.on('error', () => { clearTimeout(timer); resolve(); });
      hook.on('exit', () => { clearTimeout(timer); resolve(); });
      hook.stdin.on('error', () => {});
      hook.stdin.end(JSON.stringify({ hookEventName: event }));
    } catch { resolve(); }
  });
  const reportPermission = waiting => {
    if (!options.devx) return;
    const event = waiting ? 'DevxPermissionWaiting' : 'DevxPermissionSettled';
    hookChain = hookChain.then(() => runHook(event));
  };
  const chat = new AcpChat({ instance, log: say, onPermissionChange: reportPermission, ...(options.modelDir ? { modelMemory: fileModelMemory(options.modelDir) } : {}), ...(options.queueDir ? { queueMemory: fileQueueMemory(options.queueDir, instance) } : {}) });
  const child = spawn(options.agy, ['acp', ...options.agyArgs], { cwd, stdio: ['pipe', 'pipe', 'pipe'], env });
  let stderrTail = '';
  child.stderr.on('data', d => { stderrTail = (stderrTail + d).slice(-4000); });
  const cleanup = () => {
    try { const old = JSON.parse(readFileSync(registry, 'utf8')); if (old.instance === instance) unlinkSync(registry); } catch {}
    try { server?.close(); } catch {}
    try { unlinkSync(socket); } catch {}
  };
  // Wait for agy acp to exit (up to 5s) so it never overlaps the agy TUI that
  // a hand-off starts on the same conversation.
  const finish = code => {
    if (exiting) return; exiting = true; host?.stop(); chat.close(); cleanup();
    // Tell devx agy chat which model this conversation is on.
    if (options.handoffFile && chat.chosenModel) try { writeFileSync(options.handoffFile, `${chat.sessionId}\n${chat.chosenModel}`, { mode: 0o600 }); } catch {}
    if (process.stdin.isTTY) try { process.stdin.setRawMode(false); } catch {}
    if (child.exitCode !== null || child.signalCode !== null) process.exit(code);
    const force = setTimeout(() => { try { child.kill('SIGKILL'); } catch {} setTimeout(() => process.exit(code), 200); }, 5000);
    child.once('exit', () => { clearTimeout(force); process.exit(code); });
    try { child.kill(); } catch { process.exit(code); }
  };
  const acp = new AcpConnection(child, {
    onNotification: (method, params) => { if (method === 'session/update' && (params.sessionId === chat.sessionId || chat.sessionId === null || chat.replaying)) chat.update(params.update); },
    onRequest: (method, params) => {
      if (method === 'session/request_permission') return new Promise(resolve => chat.requestPermission(params, resolve));
      throw Object.assign(new Error('Not supported by DevX chat'), { code: -32601 });
    },
    onExit: (code, signal) => { if (!exiting) { say(`Antigravity exited (${signal ?? code}). ${stderrTail.trim().split('\n').slice(-3).join(' ')}`); finish(1); } },
  });
  chat.attach(acp);
  child.on('error', error => { say(`Could not start ${options.agy}: ${error.message}`); finish(1); });
  for (const sig of ['SIGINT', 'SIGTERM', 'SIGHUP']) process.on(sig, () => finish(0));

  say('Starting Antigravity chat…');
  try { await chat.start({ cwd, conversation: options.conversation, continueLatest: options.continueLatest, model: options.model }); }
  catch (error) { say(`Could not start the Antigravity chat: ${error.message}`); finish(1); return; }

  const agentId = options.agentBridge ? env.DEVX_PI_AGENT_ID : '';
  let input;
  if (options.agentBridge) {
    if (!/^pa_[0-9a-f]{12}$/.test(agentId ?? '')) throw new Error('--agent-bridge needs a DevX managed agent');
    const record = join(env.DEVX_PI_AGENT_ROOT, 'agents', agentId, 'agent.json');
    chat.managed = () => { const { lease } = JSON.parse(readFileSync(record, 'utf8')); return { agent_id: agentId, lease: { holder: lease.holder, generation: lease.generation } }; };
    const { default: bridge } = await import(pathToFileURL(options.agentBridge).href);
    if (process.stdin.isTTY) input = createInterface({ input: process.stdin, output: process.stdout, prompt: '' });
    host = hostAgentBridge(chat, bridge, { say, editorText: () => input?.line ?? '' });
  }

  mkdirSync(dir, { recursive: true, mode: 0o700 });
  server = createServer(async (req, res) => {
    const auth = Buffer.from(req.headers.authorization ?? ''), expected = Buffer.from(`Bearer ${token}`);
    const reply = (status, data) => { res.writeHead(status, { 'Content-Type': 'application/json', 'Cache-Control': 'no-store' }); res.end(JSON.stringify(data)); };
    if (auth.length !== expected.length || !timingSafeEqual(auth, expected)) return reply(401, { error: 'Unauthorized' });
    const url = new URL(req.url, 'http://localhost');
    try {
      if (req.method === 'GET' && url.pathname === '/snapshot') return reply(200, chat.snapshot());
      if (req.method === 'GET' && url.pathname === '/wait') {
        const sinceRaw = url.searchParams.get('since'), timeoutRaw = url.searchParams.get('timeout');
        if (!/^\d+$/.test(sinceRaw ?? '') || (timeoutRaw !== null && !/^\d+$/.test(timeoutRaw))) return reply(400, { error: 'Invalid wait query' });
        const since = Number(sinceRaw);
        const timeoutMs = timeoutRaw === null ? 10000 : Math.max(100, Math.min(15000, Number(timeoutRaw)));
        const initialSnap = chat.snapshot();
        if (initialSnap.revision !== since) return reply(200, initialSnap);
        await chat.waitForChange(since, timeoutMs, req);
        if (exiting || chat.closed) return reply(409, { error: 'Connection changed' });
        if (req.destroyed || res.writableEnded) return;
        const snap = chat.snapshot();
        if (snap.revision === since) { res.writeHead(204, { 'Cache-Control': 'no-store' }); res.end(); return; }
        return reply(200, snap);
      }
      if (req.method === 'GET' && url.pathname === '/capabilities') return reply(200, chat.capabilities());
      if (req.method === 'GET' && url.pathname === '/image') {
        const p = url.searchParams, keys = ['instance', 'session_id', 'history_generation', 'message_id', 'index'];
        if (keys.some(k => p.getAll(k).length !== 1) || [...p.keys()].some(k => !keys.includes(k)) || !/^\d+$/.test(p.get('history_generation')) || !/^[0-7]$/.test(p.get('index'))) return reply(400, { error: 'Invalid image target' });
        try { return reply(200, chat.image({ instance: p.get('instance'), session_id: p.get('session_id'), history_generation: Number(p.get('history_generation')), message_id: p.get('message_id'), index: Number(p.get('index')) })); }
        catch (error) { return reply(error.status ?? 409, { error: error.message }); }
      }
      if (req.method === 'GET' && url.pathname === '/history') return reply(200, chat.historyPage({ before: url.searchParams.get('before') ?? undefined, limit: url.searchParams.has('limit') ? Number(url.searchParams.get('limit')) : 50 }));
      if (req.method === 'GET' && url.pathname === '/tool-output') {
        const ids = url.searchParams.getAll('id');
        if (!ids.length || ids.length > 25) return reply(400, { error: 'Provide 1 to 25 id values' });
        return reply(200, chat.toolOutputs(ids));
      }
      if (req.method === 'GET' && url.pathname === '/commands') { const r = chat.receipt(url.searchParams.get('request_id')); return reply(r ? 200 : 404, r ?? { error: 'Request not recorded; do not automatically resend' }); }
      if (req.method === 'POST' && url.pathname === '/commands') {
        const chunks = []; let size = 0;
        for await (const chunk of req) { size += chunk.length; if (size > 5 * 1024 * 1024) return reply(413, { error: 'Command too large' }); chunks.push(chunk); }
        return reply(200, chat.command(JSON.parse(Buffer.concat(chunks).toString('utf8')), { cwd }));
      }
    } catch (error) { return reply(409, { error: String(error?.message ?? error) }); }
    reply(404, { error: 'Not found' });
  });
  server.requestTimeout = 20000; server.headersTimeout = 3000;
  await new Promise((resolve, reject) => { server.once('error', reject); server.listen(socket, resolve); });
  chmodSync(socket, 0o600);
  const writeRegistry = () => atomic(registry, { protocol: 1, agent: 'agy', instance, session_id: chat.sessionId, pane_id: pane, pid: process.pid, socket, token, worktree, session_instance: env.DEVX_PI_CHAT_SESSION_INSTANCE ?? '', session_created_at: env.DEVX_PI_CHAT_SESSION_CREATED_AT ?? '', container_id: '', ...(agentId ? { read_only: true, managed_agent_id: agentId } : {}) });
  writeRegistry();
  let lastSession = chat.sessionId, lastLine = '';
  const shown = new Set(chat.messages.map(m => m.id));
  chat.onChange = () => {
    if (chat.sessionId !== lastSession) { lastSession = chat.sessionId; writeRegistry(); }
    const line = chat.waiting ? `Needs you: ${chat.waiting.title}` : chat.runId ? 'Working…' : 'Idle';
    if (host) {
      host.progress();
      // The pane is where a person follows a managed agent, so show the chat.
      for (const m of chat.messages) if (!m.streaming && !shown.has(m.id)) { shown.add(m.id); say(`\n${m.role === 'tool' ? '·' : m.role === 'user' ? '>' : 'agy:'} ${boundedText(m.text, 4000) ?? m.text}`); }
      if (chat.waiting && line !== lastLine) say(chat.waiting.options.map((o, i) => `  ${i + 1}. ${o}`).join('\n'));
    }
    if (line !== lastLine) { lastLine = line; say(`[${new Date().toLocaleTimeString()}] ${line}`); }
  };
  say(`Antigravity chat ready${chat.title ? ` · ${chat.title}` : ''} (conversation ${chat.sessionId}).`);
  if (host) {
    say('Managed by DevX. Type a message to take control; /devx-release hands it back, /stop stops the turn.');
    input?.on('line', text => { host.line(text).catch(error => say(`Could not do that: ${error.message}`)); });
    input?.on('SIGINT', () => { host.line('/stop').catch(error => say(error.message)); });
    host.start();
    return;
  }
  say('Open Chat for this window in DevX. Keys here: t = agy terminal UI, q = quit.');

  if (process.stdin.isTTY) {
    process.stdin.setRawMode(true); process.stdin.resume(); process.stdin.setEncoding('utf8');
    process.stdin.on('data', key => {
      if (key === 'q' || key === '\u0003') finish(0);
      if (key === 't') {
        if (chat.runId || chat.waiting || chat.controlPending) { say('Antigravity is busy; stop it or wait before switching to the terminal UI.'); return; }
        if (options.handoffFile) { try { writeFileSync(options.handoffFile, `${chat.sessionId}\n${chat.chosenModel}`, { mode: 0o600 }); } catch (error) { say(`Could not hand off: ${error.message}`); return; } }
        say('Switching to the agy terminal UI…');
        finish(HANDOFF_EXIT);
      }
    });
  }
}

if (process.argv[1] && import.meta.url === new URL(`file://${process.argv[1]}`).href) {
  main().catch(error => { process.stderr.write(`devx agy chat: ${error.message}\n`); process.exit(1); });
}
