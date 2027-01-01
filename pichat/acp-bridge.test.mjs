import test from 'node:test';
import assert from 'node:assert/strict';
import { PassThrough } from 'node:stream';
import { EventEmitter } from 'node:events';
import { spawn, spawnSync } from 'node:child_process';
import { mkdirSync, mkdtempSync, readdirSync, readFileSync, rmSync, statSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { AcpChat, AcpConnection, fileModelMemory, fileQueueMemory } from './acp-bridge.mjs';

// Shapes below are trimmed from a real `agy acp` 1.6.0 transcript.
const SESSION = {
  sessionId: 'b47a3b26-a57c-4278-a51f-67dd9f5e6540',
  models: { currentModelId: 'gemini-4-neon-high', availableModels: [{ modelId: 'gemini-4-neon-high', name: 'Gemini 4 Neon (High)' }, { modelId: 'gemini-4-neon-low', name: 'Gemini 4 Neon (Low)' }] },
  modes: { currentModeId: 'default', availableModes: [{ id: 'default', name: 'Default' }, { id: 'plan', name: 'Plan' }] },
};
const INIT = { protocolVersion: 1, agentCapabilities: { loadSession: true, promptCapabilities: { image: true } }, agentInfo: { name: 'Antigravity ACP Server', version: '1.6.0' } };

function fakeAcp(handlers = {}) {
  const calls = [], notes = [];
  let resolvePrompt;
  return {
    calls, notes,
    finishPrompt: result => resolvePrompt(result),
    request(method, params) {
      calls.push([method, params]);
      if (method === 'session/prompt') return new Promise(r => { resolvePrompt = r; });
      if (handlers[method]) return Promise.resolve(handlers[method](params));
      if (method === 'initialize') return Promise.resolve(INIT);
      if (method === 'session/new') return Promise.resolve(SESSION);
      return Promise.resolve({});
    },
    notify(method, params) { notes.push([method, params]); },
  };
}
const tick = () => new Promise(r => setImmediate(r));
const uuid = n => `00000000-0000-4000-8000-${String(n).padStart(12, '0')}`;

async function started(handlers) {
  const chat = new AcpChat({ instance: 'inst-1' });
  const acp = fakeAcp(handlers);
  chat.attach(acp);
  await chat.start({ cwd: '/w', continueLatest: false });
  return { chat, acp, cmd: (action, extra = {}) => chat.command({ instance: 'inst-1', session_id: chat.sessionId, request_id: uuid(++started.n), action, ...extra }, { cwd: '/w' }) };
}
started.n = 0;

test('new conversation exposes models, modes and an idle Pi-compatible snapshot', async () => {
  const { chat } = await started();
  const snap = chat.snapshot();
  assert.equal(snap.agent, 'agy');
  assert.equal(snap.state, 'idle');
  assert.equal(snap.session_id, SESSION.sessionId);
  assert.equal(snap.model, 'agy/gemini-4-neon-high');
  assert.equal(snap.capabilities.queue, true);
  assert.equal(snap.capabilities.queue_edit, true);
  assert.equal(snap.capabilities.thinking, false);
  assert.equal(snap.capabilities.images, true);
  const caps = chat.capabilities();
  assert.deepEqual(caps.models.map(m => m.id), ['gemini-4-neon-high', 'gemini-4-neon-low']);
  assert.ok(caps.commands.some(c => c.name === 'mode'));
  assert.match(caps.agent_version, /Antigravity 1\.6\.0/);
});

test('a turn streams text and tools, asks permission and settles', async () => {
  const { chat, acp, cmd } = await started();
  const sent = cmd('send', { text: 'run it' });
  assert.equal(sent.state, 'accepted');
  let snap = chat.snapshot();
  assert.equal(snap.state, 'running');
  assert.equal(snap.messages[0].role, 'user');
  const prompt = acp.calls.find(([m]) => m === 'session/prompt')[1];
  assert.deepEqual(prompt.prompt, [{ type: 'text', text: 'run it' }]);

  // A plain send while a turn runs must say how to deliver it.
  assert.equal(cmd('send', { text: 'again' }).state, 'rejected');

  chat.update({ sessionUpdate: 'tool_call', toolCallId: 'call_1', name: 'run_command', status: 'in_progress', kind: 'execute', title: 'echo hi > out.txt', rawInput: { CommandLine: 'echo hi > out.txt' } });
  snap = chat.snapshot();
  const tool = snap.messages.find(m => m.id === 'tool:call_1');
  assert.equal(tool.role, 'tool');
  assert.equal(tool.streaming, true);
  assert.equal(snap.activity, 'working');

  let answered;
  chat.requestPermission({ sessionId: chat.sessionId, toolCall: { title: 'echo hi > out.txt', kind: 'execute', name: 'run_command' }, options: [{ optionId: 'allow', name: 'Allow', kind: 'allow_once' }, { optionId: 'deny', name: 'Deny', kind: 'reject_once' }] }, r => { answered = r; });
  snap = chat.snapshot();
  assert.equal(snap.state, 'waiting');
  assert.equal(snap.waiting.kind, 'select');
  assert.deepEqual(snap.waiting.options, ['Allow', 'Deny']);
  assert.equal(cmd('answer', { prompt_id: snap.waiting.id, value: 'Maybe' }).state, 'rejected');
  assert.equal(cmd('answer', { prompt_id: snap.waiting.id, value: 'Allow' }).state, 'accepted');
  assert.deepEqual(answered, { outcome: { outcome: 'selected', optionId: 'allow' } });

  chat.update({ sessionUpdate: 'tool_call_update', toolCallId: 'call_1', status: 'completed', title: 'echo hi > out.txt', content: [{ type: 'content', content: { type: 'text', text: 'Command exited with code 0.' } }] });
  chat.update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'Wrote ' }, messageId: 'step-5' });
  chat.update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'out.txt.' }, messageId: 'step-5' });
  snap = chat.snapshot();
  assert.equal(snap.activity, 'writing');
  assert.match(snap.messages.find(m => m.id === 'tool:call_1').text, /exited with code 0/);
  assert.equal(snap.messages.at(-1).text, 'Wrote out.txt.');
  assert.equal(snap.messages.at(-1).streaming, true);

  acp.finishPrompt({ stopReason: 'end_turn' });
  await tick(); await tick();
  snap = chat.snapshot();
  assert.equal(snap.state, 'idle');
  assert.equal(snap.run_id, undefined);
  assert.ok(snap.messages.every(m => !m.streaming));
});

test('stop cancels the pending permission and the turn', async () => {
  const { chat, acp, cmd } = await started();
  cmd('send', { text: 'go' });
  const runId = chat.snapshot().run_id;
  let answered;
  chat.requestPermission({ sessionId: chat.sessionId, toolCall: {}, options: [{ optionId: 'allow', name: 'Allow' }] }, r => { answered = r; });
  assert.equal(cmd('stop', { run_id: 'other-run' }).state, 'rejected');
  assert.equal(cmd('stop', { run_id: runId }).state, 'accepted');
  assert.deepEqual(answered, { outcome: { outcome: 'cancelled' } });
  assert.deepEqual(acp.notes, [['session/cancel', { sessionId: chat.sessionId }]]);
  acp.finishPrompt({ stopReason: 'cancelled' });
  await tick(); await tick();
  const snap = chat.snapshot();
  assert.equal(snap.state, 'idle');
  assert.equal(snap.messages.at(-1).text, '[Stopped]');
});

test('continue loads the latest worktree conversation and replays its history', async () => {
  const chat = new AcpChat({ instance: 'inst-2' });
  const acp = fakeAcp({
    'session/list': () => ({ sessions: [{ sessionId: 'old', updatedAt: '2026-12-01T00:00:00Z' }, { sessionId: 'latest', title: 'Fix it', updatedAt: '2026-12-17T00:00:00Z' }] }),
    'session/load': params => {
      chat.update({ sessionUpdate: 'user_message_chunk', content: { type: 'text', text: 'Read hello.txt' } });
      chat.update({ sessionUpdate: 'tool_call', toolCallId: 'c1', name: 'read_file', status: 'completed', title: 'File hello.txt' });
      chat.update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'It says ' } });
      chat.update({ sessionUpdate: 'agent_message_chunk', content: { type: 'text', text: 'hello.' } });
      chat.update({ sessionUpdate: 'user_message_chunk', content: { type: 'text', text: 'Thanks' } });
      return { ...SESSION, sessionId: params.sessionId };
    },
  });
  chat.attach(acp);
  await chat.start({ cwd: '/w', continueLatest: true });
  assert.equal(chat.sessionId, 'latest');
  const snap = chat.snapshot();
  assert.deepEqual(snap.messages.map(m => [m.role, m.text]), [['user', 'Read hello.txt'], ['tool', 'File hello.txt'], ['assistant', 'It says hello.'], ['user', 'Thanks']]);
  assert.ok(snap.messages.every(m => !m.streaming));
  assert.equal(snap.state, 'idle');
  const page = chat.historyPage({ before: snap.messages[2].id, limit: 1 });
  assert.equal(page.messages[0].role, 'tool');
  assert.equal(page.has_more, true);
});

test('commands: mode, new conversation, agy slash commands and rejections', async () => {
  const { chat, acp, cmd } = await started();
  const mode = cmd('command', { text: '/mode plan' });
  await tick(); await tick();
  assert.equal(chat.receipt(mode.request_id).state, 'accepted');
  assert.deepEqual(acp.calls.find(([m]) => m === 'session/set_mode')[1], { sessionId: SESSION.sessionId, modeId: 'plan' });
  assert.equal(cmd('command', { text: '/mode nope' }).state, 'rejected');
  assert.equal(cmd('command', { text: '/unknown' }).state, 'rejected');
  chat.update({ sessionUpdate: 'available_commands_update', availableCommands: [{ name: 'compact', description: 'Compact' }] });
  const compact = cmd('command', { text: '/compact' });
  assert.equal(compact.state, 'accepted');
  assert.equal(compact.result, undefined, 'a sent command leaves no result to dismiss');
  assert.equal(chat.snapshot().state, 'running');
  acp.finishPrompt({ stopReason: 'end_turn' }); await tick(); await tick();

  const model = cmd('set_model', { provider: 'agy', model_id: 'gemini-4-neon-low' });
  await tick(); await tick();
  assert.equal(chat.receipt(model.request_id).state, 'accepted');
  assert.equal(chat.snapshot().model, 'agy/gemini-4-neon-low');
  assert.equal(cmd('set_model', { provider: 'agy', model_id: 'nope' }).state, 'rejected');
  assert.equal(cmd('set_thinking', { level: 'high' }).state, 'rejected');
  assert.equal(cmd('send', { text: 'x', delivery: 'sideways' }).state, 'rejected');

  const generation = chat.snapshot().history_generation;
  let n = 0;
  acp.request = (method, params) => { acp.calls.push([method, params]); return Promise.resolve({ ...SESSION, sessionId: `fresh-${++n}` }); };
  const fresh = cmd('command', { text: '/new' });
  await tick(); await tick();
  assert.equal(chat.receipt(fresh.request_id).state, 'accepted');
  assert.equal(chat.receipt(fresh.request_id).result, undefined);
  assert.equal(chat.sessionId, 'fresh-1');
  assert.equal(chat.snapshot().messages.length, 0);
  assert.equal(chat.snapshot().history_generation, generation + 1);
});

test('a chosen model is used from the start and survives reopening the conversation', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'agy-model-'));
  try {
    const open = async (options, handlers) => {
      const chat = new AcpChat({ instance: 'inst-1', modelMemory: fileModelMemory(join(dir, 'models')) });
      const acp = fakeAcp({ 'session/load': () => SESSION, ...handlers });
      chat.attach(acp);
      await chat.start({ cwd: '/w', ...options });
      return { chat, switched: acp.calls.filter(([m]) => m === 'session/set_model').map(([, p]) => p.modelId) };
    };
    const first = await open({ model: 'gemini-4-neon-low' });
    assert.deepEqual(first.switched, ['gemini-4-neon-low']);
    assert.equal(first.chat.snapshot().model, 'agy/gemini-4-neon-low');
    // agy reports its default again after a load; the choice is put back.
    const reopened = await open({ conversation: SESSION.sessionId });
    assert.deepEqual(reopened.switched, ['gemini-4-neon-low']);
    assert.equal(reopened.chat.snapshot().model, 'agy/gemini-4-neon-low');
    // /new keeps it too, under the new conversation's id, which is published
    // before agy is asked to switch.
    const request = reopened.chat.acp.request;
    let published = '';
    reopened.chat.onChange = () => { published = reopened.chat.sessionId; };
    reopened.chat.acp.request = (method, params) => {
      if (method === 'session/new') return Promise.resolve({ ...SESSION, sessionId: 'second' });
      if (method === 'session/set_model') assert.equal(published, 'second');
      return request(method, params);
    };
    await reopened.chat.newConversation('/w');
    assert.equal(reopened.chat.snapshot().model, 'agy/gemini-4-neon-low');
    assert.deepEqual((await open({ conversation: 'second' })).switched, ['gemini-4-neon-low']);
    // The first conversation still has its own.
    assert.deepEqual((await open({ conversation: SESSION.sessionId })).switched, ['gemini-4-neon-low']);
    // Choosing what happens to be today's default is remembered as a choice.
    const same = await open({ conversation: 'third', model: 'gemini-4-neon-high' });
    assert.deepEqual(same.switched, []);
    const later = { ...SESSION, models: { ...SESSION.models, currentModelId: 'gemini-4-neon-low' } };
    assert.deepEqual((await open({ conversation: 'third' }, { 'session/load': () => later })).switched, ['gemini-4-neon-high']);
    // It belongs to that conversation only.
    assert.deepEqual((await open({ conversation: 'another' })).switched, []);
    // A model that cannot be used is reported, and the chat still opens.
    const gone = await open({ model: 'gone' });
    assert.equal(gone.chat.snapshot().model, 'agy/gemini-4-neon-high');
    assert.match(gone.chat.snapshot().messages.at(-1).text, /Could not switch to gone/);
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test('stale binding, replayed request ids and attachments', async () => {
  const { chat, cmd } = await started();
  assert.equal(chat.command({ instance: 'other', session_id: chat.sessionId, request_id: uuid(999), action: 'send', text: 'x' }).state, 'rejected');
  const request = { instance: 'inst-1', session_id: chat.sessionId, request_id: uuid(1000), action: 'send', text: 'with file', attachments: [{ name: 'a.md', mimeType: 'text/markdown', text: '# A' }] };
  assert.equal(chat.command(request).state, 'accepted');
  assert.equal(chat.command(request).state, 'accepted', 'same id + same content returns the same receipt');
  assert.equal(chat.command({ ...request, text: 'different' }).state, 'rejected');
  assert.match(chat.snapshot().messages[0].text, /\[User-provided attached file: a\.md/);
  assert.equal(cmd('send', { text: '' }).state, 'rejected');
});

test('AcpConnection frames JSON-RPC and answers agent requests', async () => {
  const child = new EventEmitter();
  child.stdin = new PassThrough(); child.stdout = new PassThrough();
  const written = [];
  child.stdin.on('data', d => written.push(...String(d).trim().split('\n').map(JSON.parse)));
  const notes = [];
  const acp = new AcpConnection(child, { onNotification: (m, p) => notes.push([m, p]), onRequest: async method => { if (method === 'session/request_permission') return { outcome: { outcome: 'cancelled' } }; throw new Error('nope'); } });
  const pending = acp.request('initialize', { protocolVersion: 1 });
  await tick();
  assert.equal(written[0].method, 'initialize');
  child.stdout.write(JSON.stringify({ jsonrpc: '2.0', method: 'session/update', params: { sessionId: 's', update: { sessionUpdate: 'usage_update' } } }) + '\n');
  child.stdout.write(JSON.stringify({ jsonrpc: '2.0', id: written[0].id, result: { ok: 1 } }) + '\n{"jsonrpc":"2.0","id":7,"method":"session/request_permission","params":{}}\n{"jsonrpc":"2.0","id":8,"method":"fs/read_text_file","params":{}}\n');
  assert.deepEqual(await pending, { ok: 1 });
  await tick(); await tick();
  assert.equal(notes[0][0], 'session/update');
  assert.deepEqual(written.find(m => m.id === 7).result, { outcome: { outcome: 'cancelled' } });
  assert.equal(written.find(m => m.id === 8).error.code, -32601);
  const failing = acp.request('session/prompt', {});
  child.emit('exit', 1, null);
  await assert.rejects(failing, /exited/);
});

test('overlapping permission requests queue and stop cancels every one', async () => {
  const { chat, cmd } = await started();
  cmd('send', { text: 'parallel' });
  const answers = [];
  const ask = name => chat.requestPermission({ sessionId: chat.sessionId, toolCall: { title: name }, options: [{ optionId: 'allow', name: 'Allow' }, { optionId: 'deny', name: 'Deny' }] }, r => answers.push([name, r]));
  ask('one'); ask('two'); ask('three');
  let snap = chat.snapshot();
  assert.equal(snap.waiting.title, 'Allow: one');
  assert.equal(cmd('answer', { prompt_id: snap.waiting.id, value: 'Deny' }).state, 'accepted');
  snap = chat.snapshot();
  assert.equal(snap.state, 'waiting');
  assert.equal(snap.waiting.title, 'Allow: two', 'the next request is shown after answering');
  assert.equal(cmd('stop', { run_id: snap.run_id }).state, 'accepted');
  assert.deepEqual(answers, [
    ['one', { outcome: { outcome: 'selected', optionId: 'deny' } }],
    ['two', { outcome: { outcome: 'cancelled' } }],
    ['three', { outcome: { outcome: 'cancelled' } }],
  ]);
  assert.equal(chat.snapshot().waiting, undefined);
});

test('a conversation switch keeps the chat busy until it settles', async () => {
  const { chat, acp, cmd } = await started();
  let finishNew;
  acp.request = (method, params) => { acp.calls.push([method, params]); return method === 'session/new' ? new Promise(r => { finishNew = () => r({ ...SESSION, sessionId: 'fresh' }); }) : Promise.resolve({}); };
  const fresh = cmd('command', { text: '/new' });
  assert.equal(chat.snapshot().state, 'running');
  assert.equal(cmd('send', { text: 'too early' }).state, 'rejected');
  finishNew(); await tick(); await tick();
  assert.equal(chat.receipt(fresh.request_id).state, 'accepted');
  assert.equal(chat.snapshot().state, 'idle');
  assert.equal(chat.sessionId, 'fresh');
});

test('a conversation that cannot be reopened starts a new one', async () => {
  const chat = new AcpChat({ instance: 'inst-3' });
  const acp = fakeAcp({ 'session/load': () => { throw new Error('not found'); } });
  acp.request = (method, params) => { acp.calls.push([method, params]); if (method === 'session/load') return Promise.reject(new Error('not found')); if (method === 'initialize') return Promise.resolve(INIT); return Promise.resolve(SESSION); };
  chat.attach(acp);
  await chat.start({ cwd: '/w', conversation: 'deleted-conv' });
  assert.equal(chat.sessionId, SESSION.sessionId);
  assert.ok(acp.calls.some(([m]) => m === 'session/new'));
});

test('partial tool updates keep earlier fields', async () => {
  const { chat, cmd } = await started();
  cmd('send', { text: 'x' });
  chat.update({ sessionUpdate: 'tool_call', toolCallId: 'k', name: 'read_file', status: 'in_progress', title: 'File a.txt' });
  chat.update({ sessionUpdate: 'tool_call_update', toolCallId: 'k', content: [{ type: 'content', content: { type: 'text', text: 'contents' } }] });
  let m = chat.snapshot().messages.find(x => x.id === 'tool:k');
  assert.equal(m.text, 'File a.txt\ncontents');
  assert.equal(m.streaming, true, 'no status in the update: still running');
  chat.update({ sessionUpdate: 'tool_call_update', toolCallId: 'k', status: 'completed' });
  m = chat.snapshot().messages.find(x => x.id === 'tool:k');
  assert.equal(m.text, 'File a.txt\ncontents', 'status-only completion keeps the output');
  assert.equal(m.streaming, false);
});

test('late permission requests after Stop are cancelled; duplicate labels stay distinct', async () => {
  const { chat, cmd } = await started();
  cmd('send', { text: 'x' });
  const runId = chat.snapshot().run_id;
  cmd('stop', { run_id: runId });
  let late;
  chat.requestPermission({ sessionId: chat.sessionId, toolCall: {}, options: [{ optionId: 'a', name: 'Allow' }] }, r => { late = r; });
  assert.deepEqual(late, { outcome: { outcome: 'cancelled' } });
  assert.equal(chat.snapshot().state, 'running', 'still waiting for the cancelled prompt to resolve, but no question');
  const other = await started();
  other.cmd('send', { text: 'y' });
  let answer;
  other.chat.requestPermission({ sessionId: other.chat.sessionId, toolCall: {}, options: [{ optionId: 'once', name: 'Allow' }, { optionId: 'always', name: 'Allow' }] }, r => { answer = r; });
  const w = other.chat.snapshot().waiting;
  assert.deepEqual(w.options, ['Allow', 'Allow (2)']);
  other.cmd('answer', { prompt_id: w.id, value: 'Allow (2)' });
  assert.deepEqual(answer, { outcome: { outcome: 'selected', optionId: 'always' } });
});

test('catalog revision changes when commands or mode change', async () => {
  const { chat } = await started();
  const r0 = chat.snapshot().catalog_revision;
  chat.update({ sessionUpdate: 'available_commands_update', availableCommands: [{ name: 'compact' }] });
  const r1 = chat.snapshot().catalog_revision;
  chat.update({ sessionUpdate: 'current_mode_update', currentModeId: 'plan' });
  assert.ok(r1 > r0 && chat.snapshot().catalog_revision > r1);
  assert.match(chat.capabilities().commands.find(c => c.name === 'mode').description, /Current: plan/);
});

test('permission prompts report Needs-you once per waiting change', async () => {
  const reports = [];
  const chat = new AcpChat({ instance: 'inst-1', onPermissionChange: waiting => reports.push(waiting) });
  const acp = fakeAcp();
  chat.attach(acp);
  await chat.start({ cwd: '/w', continueLatest: false });
  chat.command({ instance: 'inst-1', session_id: chat.sessionId, request_id: uuid(900), action: 'send', text: 'go' }, { cwd: '/w' });
  const ask = () => chat.requestPermission({ sessionId: chat.sessionId, toolCall: {}, options: [{ optionId: 'allow', name: 'Allow' }] }, () => {});
  ask(); ask();
  assert.deepEqual(reports, [true], 'a second queued request does not report again');
  chat.command({ instance: 'inst-1', session_id: chat.sessionId, request_id: uuid(901), action: 'answer', prompt_id: chat.waiting.id, value: 'Allow' }, { cwd: '/w' });
  assert.deepEqual(reports, [true], 'still waiting on the next request');
  chat.command({ instance: 'inst-1', session_id: chat.sessionId, request_id: uuid(902), action: 'answer', prompt_id: chat.waiting.id, value: 'Allow' }, { cwd: '/w' });
  assert.deepEqual(reports, [true, false]);
  ask();
  acp.finishPrompt({ stopReason: 'end_turn' });
  await tick();
  assert.deepEqual(reports, [true, false, true, false], 'the end of the turn settles a pending request');
});

// An agy that answers each session/prompt only when told to, oldest first.
function holdPrompts(acp) {
  const open = [], request = acp.request;
  acp.request = (method, params) => {
    if (method !== 'session/prompt') return request(method, params);
    acp.calls.push([method, params]);
    return new Promise((resolve, reject) => open.push({ resolve, reject }));
  };
  return {
    texts: () => acp.calls.filter(([m]) => m === 'session/prompt').map(([, p]) => p.prompt[0].text),
    end: async (stopReason = 'end_turn') => { open.shift().resolve({ stopReason }); await tick(); await tick(); },
    fail: async () => { open.shift().reject(new Error('quota')); await tick(); await tick(); },
  };
}

test('queued messages wait for the turn, can be edited or removed, and go one per turn', async () => {
  const { chat, acp, cmd } = await started();
  const prompts = holdPrompts(acp);
  cmd('send', { text: 'first' });
  const a = cmd('send', { text: 'second', delivery: 'followUp', attachments: [{ name: 'a.md', mimeType: 'text/markdown', text: '# A' }] });
  const b = cmd('send', { text: 'dropped', delivery: 'followUp' });
  cmd('send', { text: 'third', delivery: 'followUp' });
  assert.equal(a.state, 'accepted');
  assert.deepEqual(prompts.texts(), ['first'], 'nothing reaches agy while it works');
  let snap = chat.snapshot();
  assert.deepEqual(snap.queued_followups.map(q => [q.text, q.status, q.text_attachment_count]), [['second', 'queued', 1], ['dropped', 'queued', 0], ['third', 'queued', 0]]);
  assert.equal(snap.messages.filter(m => m.role === 'user').length, 1, 'queued messages are not in the conversation yet');

  assert.equal(cmd('queue_update', { queue_id: a.request_id, expected_version: 1, text: '/compact' }).state, 'rejected');
  assert.equal(cmd('queue_update', { queue_id: a.request_id, expected_version: 1, text: 'second, edited' }).state, 'accepted');
  assert.equal(cmd('queue_update', { queue_id: a.request_id, expected_version: 1, text: 'stale' }).state, 'rejected');
  assert.equal(cmd('queue_remove', { queue_id: b.request_id, expected_version: 1 }).state, 'accepted');

  await prompts.end();
  assert.equal(prompts.texts().length, 2, 'one message per turn');
  assert.match(prompts.texts()[1], /^second, edited\n\n\[User-provided attached file: a\.md/);
  assert.equal(chat.snapshot().state, 'running');
  assert.equal(cmd('queue_remove', { queue_id: a.request_id, expected_version: 2 }).state, 'rejected', 'already sent');
  await prompts.end();
  assert.equal(prompts.texts()[2], 'third');
  await prompts.end();
  snap = chat.snapshot();
  assert.equal(snap.state, 'idle');
  assert.deepEqual(snap.queued_followups, []);
});

test('a redirect joins the running turn, which ends with its last prompt', async () => {
  const { chat, acp, cmd } = await started();
  const prompts = holdPrompts(acp);
  cmd('send', { text: 'first' });
  const runId = chat.snapshot().run_id;
  cmd('send', { text: 'later', delivery: 'followUp' });
  assert.equal(cmd('send', { text: 'change of plan', delivery: 'steer' }).state, 'accepted');
  assert.deepEqual(prompts.texts(), ['first', 'change of plan']);
  // agy ends the first request at once and keeps working on the second.
  await prompts.end();
  let snap = chat.snapshot();
  assert.equal(snap.state, 'running');
  assert.equal(snap.run_id, runId, 'Stop still targets this run');
  assert.equal(prompts.texts().length, 2, 'the queue waits for the redirected turn');
  chat.requestPermission({ sessionId: chat.sessionId, toolCall: {}, options: [{ optionId: 'allow', name: 'Allow' }] }, () => {});
  assert.equal(chat.snapshot().state, 'waiting', 'permissions still work after a redirect');
  assert.equal(cmd('send', { text: 'no', delivery: 'steer' }).state, 'rejected');
  cmd('answer', { prompt_id: chat.waiting.id, value: 'Allow' });
  await prompts.end();
  assert.deepEqual(prompts.texts(), ['first', 'change of plan', 'later']);
  await prompts.end();
  snap = chat.snapshot();
  assert.equal(snap.state, 'idle');
  assert.deepEqual(snap.messages.filter(m => m.role === 'user').map(m => m.text), ['first', 'change of plan', 'later']);
});

test('stop and failed turns pause the queue until it is resumed', async () => {
  const { chat, acp, cmd } = await started();
  const prompts = holdPrompts(acp);
  cmd('send', { text: 'first' });
  cmd('send', { text: 'redirect', delivery: 'steer' });
  cmd('send', { text: 'one', delivery: 'followUp' });
  cmd('send', { text: 'two', delivery: 'followUp' });
  assert.equal(cmd('queue_resume').state, 'rejected', 'not paused');
  assert.equal(cmd('stop', { run_id: chat.snapshot().run_id }).state, 'accepted');
  assert.equal(cmd('send', { text: 'too late', delivery: 'steer' }).state, 'rejected');
  await prompts.end('cancelled'); await prompts.end('cancelled');
  let snap = chat.snapshot();
  assert.equal(snap.state, 'idle');
  assert.equal(snap.queue_paused, true);
  assert.equal(snap.messages.filter(m => m.text === '[Stopped]').length, 1);
  assert.equal(prompts.texts().length, 2);
  assert.match(cmd('command', { text: '/new' }).error, /queued messages/);

  assert.equal(cmd('queue_resume').state, 'accepted');
  assert.equal(prompts.texts()[2], 'one');
  await prompts.fail();
  snap = chat.snapshot();
  assert.equal(snap.queue_paused, true, 'a failing agy does not use up the queue');
  assert.deepEqual(snap.queued_followups.map(q => q.text), ['two']);
});

test('prompts answered together still settle once', async () => {
  for (const stopReason of ['cancelled', 'end_turn']) {
    const { chat, acp, cmd } = await started();
    const prompts = holdPrompts(acp);
    cmd('send', { text: 'first' });
    cmd('send', { text: 'redirect', delivery: 'steer' });
    cmd('send', { text: 'one', delivery: 'followUp' });
    cmd('send', { text: 'two', delivery: 'followUp' });
    if (stopReason === 'cancelled') cmd('stop', { run_id: chat.snapshot().run_id });
    await Promise.all([prompts.end(stopReason), prompts.end(stopReason)]);
    const snap = chat.snapshot();
    const stopped = stopReason === 'cancelled';
    assert.equal(snap.messages.filter(m => m.text === '[Stopped]').length, stopped ? 1 : 0);
    assert.equal(snap.state, stopped ? 'idle' : 'running');
    assert.deepEqual(prompts.texts().slice(2), stopped ? [] : ['one'], 'only one queued message is sent');
  }
});

test('a message queued during a model switch is refused, and the queue continues after one', async () => {
  const { chat, acp, cmd } = await started();
  const prompts = holdPrompts(acp);
  cmd('set_model', { provider: 'agy', model_id: 'gemini-4-neon-low' });
  assert.equal(cmd('send', { text: 'x', delivery: 'followUp' }).state, 'rejected');
  await tick(); await tick();
  assert.equal(chat.snapshot().state, 'idle');
  // Nothing to wait for by the time it arrives: it is simply sent.
  assert.equal(cmd('send', { text: 'late', delivery: 'followUp' }).state, 'accepted');
  assert.deepEqual(prompts.texts(), ['late']);
});

test('the queue survives a restart, paused, and is never sent twice', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'agy-queue-'));
  try {
    const queues = join(dir, 'queues');
    let runs = 0;
    const open = async () => {
      const chat = new AcpChat({ instance: 'inst-1', queueMemory: fileQueueMemory(queues, `run-${++runs}`) });
      const acp = fakeAcp({ 'session/load': () => SESSION });
      chat.attach(acp);
      const prompts = holdPrompts(acp);
      await chat.start({ cwd: '/w', conversation: SESSION.sessionId });
      return { chat, prompts, cmd: (action, extra) => chat.command({ instance: 'inst-1', session_id: chat.sessionId, request_id: uuid(++started.n), action, ...extra }) };
    };
    const first = await open();
    first.cmd('send', { text: 'go' });
    first.cmd('send', { text: 'one', delivery: 'followUp' });
    first.cmd('send', { text: 'two', delivery: 'followUp' });
    const [file] = readdirSync(queues);
    if (process.platform !== 'win32') assert.equal(statSync(join(queues, file)).mode & 0o777, 0o600);
    await first.prompts.end();
    assert.equal(first.prompts.texts()[1], 'one');
    first.chat.close();
    await first.prompts.end();
    assert.equal(first.prompts.texts().length, 2, 'a closing chat sends nothing more');
    assert.match(first.cmd('send', { text: 'too late' }).error, /closing/);

    const second = await open();
    const snap = second.chat.snapshot();
    assert.deepEqual(snap.queued_followups.map(q => q.text), ['two']);
    assert.equal(snap.queue_paused, true);
    assert.deepEqual(second.prompts.texts(), []);
    second.cmd('queue_resume');
    assert.deepEqual(second.prompts.texts(), ['two']);
    assert.deepEqual(readdirSync(queues), [], 'an empty queue leaves no file');

    for (const content of ['{"items":[{}]}', '{"items":', 'null', '{}']) {
      writeFileSync(join(queues, file), content);
      const damaged = await open();
      assert.match(damaged.chat.snapshot().queue_error, /could not be read/);
      assert.equal(damaged.chat.snapshot().state, 'idle', 'the chat still opens');
      damaged.cmd('send', { text: 'go' });
      assert.equal(damaged.cmd('send', { text: 'new', delivery: 'followUp' }).state, 'rejected');
      assert.equal(readFileSync(join(queues, file), 'utf8'), content, 'a damaged file is kept');
    }
    rmSync(join(queues, file), { force: true });

    // A lock left by a killed chat is cleared; a fresh one is respected.
    const lock = join(queues, file.replace('.json', '.lock')), memory = fileQueueMemory(queues, 'run-x');
    const dead = spawnSync(process.execPath, ['-e', '']).pid;
    mkdirSync(lock); writeFileSync(join(lock, `${dead}-x`), '');
    assert.deepEqual(memory.read(SESSION.sessionId), []);
    assert.deepEqual(readdirSync(queues), []);
    mkdirSync(lock); writeFileSync(join(lock, `${process.pid}-x`), '');
    assert.throws(() => memory.write(SESSION.sessionId, []), /busy/);
    rmSync(lock, { recursive: true });

    // Two chats on one conversation: the newer owns the queue.
    const older = await open();
    older.cmd('send', { text: 'go' });
    older.cmd('send', { text: 'shared', delivery: 'followUp' });
    const newer = await open();
    await older.prompts.end();
    assert.deepEqual(older.prompts.texts(), ['go'], 'the older chat no longer sends it');
    assert.match(older.chat.snapshot().queue_error, /another chat/);
    newer.cmd('queue_resume');
    assert.deepEqual(newer.prompts.texts(), ['shared']);
    assert.equal(older.cmd('queue_resume').state, 'accepted');
    assert.deepEqual(older.prompts.texts(), ['go'], 'nor after the newer one sent it');
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test('chats in several processes never send the same saved message', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'agy-race-'));
  try {
    const ids = Array.from({ length: 40 }, (_, i) => uuid(5000 + i));
    fileQueueMemory(dir, 'seed').write('conv', ids.map(id => ({ id, version: 1, text: 'x', command: { images: [], attachments: [] } })));
    // A lock left by a killed process, which all of them find at once.
    mkdirSync(join(dir, 'conv.lock')); writeFileSync(join(dir, 'conv.lock', `${spawnSync(process.execPath, ['-e', '']).pid}-x`), '');
    // Each repeatedly takes the queue over and sends until it is taken away.
    const worker = `import { fileQueueMemory } from ${JSON.stringify(new URL('./acp-bridge.mjs', import.meta.url).href)};
      for (let n = 0; n < 400; n++) {
        const memory = fileQueueMemory(${JSON.stringify(dir)}, process.pid + '-' + n);
        try { let items = memory.read('conv'); if (!items.length) break;
          while (items.length) { const [item, ...rest] = items; memory.write('conv', rest); console.log(item.id); items = rest; if (Math.random() < 0.3) break; }
        } catch (error) { if (!/busy|another chat/.test(error.message)) throw error; }
      }`;
    const runs = await Promise.all(Array.from({ length: 4 }, () => new Promise(resolve => {
      const child = spawn(process.execPath, ['--input-type=module', '-e', worker]); let out = '', err = '';
      child.stdout.on('data', d => { out += d; }); child.stderr.on('data', d => { err += d; });
      child.on('close', code => resolve({ code, out, err }));
    })));
    for (const run of runs) assert.equal(run.code, 0, run.err);
    assert.deepEqual(runs.flatMap(run => run.out.split('\n').filter(Boolean)).sort(), ids, 'each message exactly once');
    assert.deepEqual(readdirSync(dir), [], 'nothing is left behind');
  } finally { rmSync(dir, { recursive: true, force: true }); }
});

test('a late follow-up waits behind a held queue, and resume waits for stop and switches', async () => {
  const { chat, acp, cmd } = await started();
  const prompts = holdPrompts(acp);
  cmd('send', { text: 'first' });
  cmd('send', { text: 'one', delivery: 'followUp' });
  cmd('stop', { run_id: chat.snapshot().run_id });
  assert.match(cmd('queue_resume').error, /still stopping/);
  await prompts.end('cancelled');
  assert.equal(cmd('send', { text: 'two', delivery: 'followUp' }).state, 'accepted');
  assert.deepEqual(chat.snapshot().queued_followups.map(q => q.text), ['one', 'two']);
  assert.deepEqual(prompts.texts(), ['first']);
  cmd('command', { text: '/mode plan' });
  assert.equal(cmd('queue_resume').state, 'rejected');
  await tick(); await tick();
  assert.deepEqual(prompts.texts(), ['first'], 'a finished switch does not start a paused queue');
  cmd('queue_resume');
  await prompts.end();
  assert.deepEqual(prompts.texts(), ['first', 'one', 'two']);
});

test('a message queued after Stop stays paused even if the turn ends normally', async () => {
  const { chat, acp, cmd } = await started();
  const prompts = holdPrompts(acp);
  cmd('send', { text: 'first' });
  cmd('stop', { run_id: chat.snapshot().run_id });
  assert.equal(cmd('send', { text: 'later', delivery: 'followUp' }).state, 'accepted');
  await prompts.end('end_turn');
  assert.deepEqual(prompts.texts(), ['first']);
  assert.equal(chat.snapshot().queue_paused, true);
});

test('a queue that cannot be saved refuses the message', async () => {
  const { chat, cmd } = await started();
  chat.queueMemory = { read: () => [], write: () => { throw new Error('disk full'); } };
  cmd('send', { text: 'go' });
  assert.match(cmd('send', { text: 'later', delivery: 'followUp' }).error, /disk full/);
  assert.deepEqual(chat.snapshot().queued_followups, []);
});

test('sent images get previews until the conversation changes', async () => {
  const { chat, cmd, acp } = await started();
  const png = 'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8BQDwAEhQGAhKmMIQAAAABJRU5ErkJggg==';
  assert.equal(cmd('send', { text: 'look', images: [{ type: 'image', mimeType: 'image/png', data: png }] }).state, 'accepted');
  const message = chat.snapshot().messages.at(-1);
  assert.deepEqual(message.images, [{ index: 0, mime_type: 'image/png' }]);
  assert.equal(message.text, 'look', 'no [1 image] placeholder once previews exist');
  assert.equal(chat.snapshot().capabilities.image_previews, true);
  const query = { instance: 'inst-1', session_id: chat.sessionId, history_generation: chat.historyGeneration, message_id: message.id, index: 0 };
  assert.deepEqual(chat.image(query), { ...query, mime_type: 'image/png', data: png });
  assert.throws(() => chat.image({ ...query, index: 1 }), e => e.status === 404);
  assert.throws(() => chat.image({ ...query, history_generation: query.history_generation + 1 }), e => e.status === 409);
  acp.finishPrompt({ stopReason: 'end_turn' }); await tick();
  assert.equal(cmd('command', { text: '/new' }).state, 'unknown'); await tick(); await tick();
  assert.throws(() => chat.image({ ...query, session_id: chat.sessionId, history_generation: chat.historyGeneration }), e => e.status === 404);
});

test('a used-up quota holds the queue for DevX to resume; other failures hold it for the owner', async () => {
  const quota = '⚠ Individual quota reached. Please upgrade. Resets in 2h7m45s.';
  for (const [text, stopReason, by] of [[quota, 'end_turn', 'quota'], ['Half done', 'max_tokens', undefined]]) {
    const { chat, acp, cmd } = await started();
    cmd('send', { text: 'go' });
    cmd('send', { text: 'next', delivery: 'followUp' });
    chat.update({ sessionUpdate: 'agent_message_chunk', messageId: 'm1', content: { type: 'text', text } });
    acp.finishPrompt({ stopReason }); await tick();
    const snap = chat.snapshot();
    assert.equal(snap.queue_paused, true); assert.equal(snap.queue_paused_by, by); assert.equal(snap.queued_followups.length, 1);
    if (!by) continue;
    assert.equal(cmd('queue_resume', { after_message: 'a:other' }).state, 'rejected');
    assert.equal(cmd('queue_resume', { after_message: snap.messages.at(-1).id }).state, 'accepted');
    assert.equal(chat.snapshot().queue_paused_by, undefined);
    assert.equal(chat.snapshot().queued_followups.length, 0);
  }
});

test('an automatic message is refused once the conversation has moved on', async () => {
  const { chat, acp, cmd } = await started();
  cmd('send', { text: 'go' });
  chat.update({ sessionUpdate: 'agent_message_chunk', messageId: 'm1', content: { type: 'text', text: 'one' } });
  acp.finishPrompt({ stopReason: 'end_turn' }); await tick();
  assert.equal(cmd('send', { text: 'Please continue', after_message: 'a:old' }).state, 'rejected');
  assert.equal(acp.calls.filter(c => c[0] === 'session/prompt').length, 1);
  assert.equal(cmd('send', { text: 'Please continue', after_message: 'a:m1' }).state, 'accepted');
});

test('a queue the owner paused is never handed to the quota resume', async () => {
  const { chat, acp, cmd } = await started();
  cmd('send', { text: 'go' });
  cmd('send', { text: 'held', delivery: 'followUp' });
  cmd('stop', { run_id: chat.runId });
  acp.finishPrompt({ stopReason: 'cancelled' }); await tick();
  cmd('send', { text: 'something else' });
  chat.update({ sessionUpdate: 'agent_message_chunk', messageId: 'm1', content: { type: 'text', text: '⚠ Individual quota reached. Please upgrade. Resets in 2h7m45s.' } });
  acp.finishPrompt({ stopReason: 'end_turn' }); await tick();
  const snap = chat.snapshot();
  assert.equal(snap.queue_paused, true); assert.equal(snap.queue_paused_by, undefined);
  assert.equal(cmd('queue_resume', { after_message: snap.messages.at(-1).id }).state, 'rejected');
  assert.equal(chat.snapshot().queued_followups.length, 1);
});

test('two overlapping prompts that both hit the quota leave the queue to the quota resume', async () => {
  const { chat, cmd } = await started();
  const fails = [];
  chat.acp.request = () => new Promise((_, reject) => fails.push(reject));
  cmd('send', { text: 'go' });
  cmd('send', { text: 'held', delivery: 'followUp' });
  cmd('send', { text: 'redirect', delivery: 'steer' });
  for (const fail of fails) fail(new Error('RESOURCE_EXHAUSTED: quota reached'));
  await tick();
  assert.equal(fails.length, 2);
  assert.equal(chat.snapshot().state, 'idle');
  assert.equal(chat.snapshot().queue_paused_by, 'quota');
});

test('a quota line survives a reply too long for the snapshot', async () => {
  const { chat, acp, cmd } = await started();
  const line = '⚠ Individual quota reached. Please upgrade. Resets in 2h7m45s.';
  cmd('send', { text: 'go' });
  chat.update({ sessionUpdate: 'agent_message_chunk', messageId: 'm1', content: { type: 'text', text: `${'x'.repeat(65536)}\n\n${line}\n` } });
  acp.finishPrompt({ stopReason: 'end_turn' }); await tick();
  const last = chat.snapshot().messages.at(-1);
  assert.equal(last.truncated, true); assert.equal(last.error_message, line);
});

test('a held queue the owner worked past is not resumed for them', async () => {
  const { chat, acp, cmd } = await started();
  let n = 0;
  const turn = async text => { chat.update({ sessionUpdate: 'agent_message_chunk', messageId: `m${++n}`, content: { type: 'text', text } }); acp.finishPrompt({ stopReason: 'end_turn' }); await tick(); };
  const line = '⚠ Individual quota reached. Please upgrade. Resets in 2h7m45s.';
  cmd('send', { text: 'go' }); cmd('send', { text: 'merge it', delivery: 'followUp' });
  await turn(line);
  assert.equal(chat.snapshot().queue_paused_by, 'quota');
  cmd('send', { text: 'wait, look at this first' });
  await turn(line);
  assert.equal(chat.snapshot().queue_paused, true);
  assert.equal(chat.snapshot().queue_paused_by, undefined);
});

test('waitForChange returns immediately when stale, wakes on changed(), times out, and closes cleanly', async () => {
  const { chat } = await started();
  const rev = chat.revision;
  await chat.waitForChange(rev - 1, 500);
  // Keep Node's event loop alive during assertions (waitForChange unrefs its timer).
  const keepAlive = setTimeout(() => {}, 2000);
  try {
    const start = Date.now();
    const w = chat.waitForChange(rev, 2000);
    setTimeout(() => chat.changed(), 20);
    await w;
    assert.ok(Date.now() - start < 500, 'expected immediate wake on changed()');
    assert.equal(chat._waiters.size, 0);
    const tStart = Date.now();
    await chat.waitForChange(chat.revision, 100);
    assert.ok(Date.now() - tStart >= 80);
    assert.equal(chat._waiters.size, 0);
    const cw = chat.waitForChange(chat.revision, 5000);
    const cStart = Date.now();
    chat.close();
    await cw;
    assert.ok(Date.now() - cStart < 500, 'expected immediate wake on close()');
    assert.equal(chat._waiters.size, 0);
  } finally {
    clearTimeout(keepAlive);
  }
});

test('toolOutputs returns matching bounded tool entries with generation metadata', async () => {
  const { chat } = await started();
  chat.update({ sessionUpdate: 'tool_call', toolCallId: 'c1', name: 'bash', title: 'run', status: 'completed', rawOutput: 'a'.repeat(9000) });
  chat.update({ sessionUpdate: 'tool_call', toolCallId: 'c2', name: 'read', title: 'read file', status: 'in_progress' });
  chat.update({ sessionUpdate: 'agent_message_chunk', messageId: 'm1', content: { type: 'text', text: 'hello' } });
  const res = chat.toolOutputs(['tool:c1', 'tool:c2', 'a:m1', 'tool:missing']);
  assert.equal(res.instance, chat.instance);
  assert.equal(res.session_id, chat.sessionId);
  assert.equal(res.history_generation, chat.historyGeneration);
  assert.equal(res.outputs['tool:c1'].truncated, true);
  assert.equal(res.outputs['tool:c2'].streaming, true);
  assert.equal(res.outputs['a:m1'], undefined);
  assert.equal(res.outputs['tool:missing'], undefined);
});
