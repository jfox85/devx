import test from 'node:test';
import assert from 'node:assert/strict';
import { PassThrough } from 'node:stream';
import { EventEmitter } from 'node:events';
import { mkdtempSync, rmSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { AcpChat, AcpConnection, fileModelMemory } from './acp-bridge.mjs';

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
  assert.equal(snap.capabilities.queue, false);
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

  // The UI may not send while a turn runs.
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
  assert.equal(cmd('command', { text: '/compact' }).state, 'accepted');
  assert.equal(chat.snapshot().state, 'running');
  acp.finishPrompt({ stopReason: 'end_turn' }); await tick(); await tick();

  const model = cmd('set_model', { provider: 'agy', model_id: 'gemini-4-neon-low' });
  await tick(); await tick();
  assert.equal(chat.receipt(model.request_id).state, 'accepted');
  assert.equal(chat.snapshot().model, 'agy/gemini-4-neon-low');
  assert.equal(cmd('set_model', { provider: 'agy', model_id: 'nope' }).state, 'rejected');
  assert.equal(cmd('set_thinking', { level: 'high' }).state, 'rejected');
  assert.equal(cmd('send', { text: 'x', delivery: 'followUp' }).state, 'rejected');

  const generation = chat.snapshot().history_generation;
  let n = 0;
  acp.request = (method, params) => { acp.calls.push([method, params]); return Promise.resolve({ ...SESSION, sessionId: `fresh-${++n}` }); };
  const fresh = cmd('command', { text: '/new' });
  await tick(); await tick();
  assert.equal(chat.receipt(fresh.request_id).state, 'accepted');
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
