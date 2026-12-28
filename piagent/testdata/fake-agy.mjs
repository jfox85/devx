#!/usr/bin/env node
// A stand-in for `agy acp` (see docs/agy-acp-notes.md): no login, no network.
// Prompts: "ask" requests a permission, "hang" runs until cancelled, anything
// else is answered with "echo[<model>]: <prompt>".
import { createInterface } from 'node:readline';
import { randomUUID } from 'node:crypto';

if (process.argv[2] !== 'acp') process.exit(2);
const models = { currentModelId: 'gemini-4-neon-high', availableModels: ['gemini-4-neon-high', 'gemini-4-neon-low'].map(modelId => ({ modelId, name: modelId })) };
let model = models.currentModelId, open = null, asked = null;
const write = m => process.stdout.write(JSON.stringify({ jsonrpc: '2.0', ...m }) + '\n');
const update = (sessionId, body) => write({ method: 'session/update', params: { sessionId, update: body } });
const say = (sessionId, text) => update(sessionId, { sessionUpdate: 'agent_message_chunk', content: { type: 'text', text } });
createInterface({ input: process.stdin }).on('line', line => {
  const { id, method, params, result } = JSON.parse(line);
  const reply = value => write({ id, result: value });
  if (method === 'initialize') reply({ agentCapabilities: { loadSession: true }, agentInfo: { version: 'fake' } });
  else if (method === 'session/new') reply({ sessionId: randomUUID(), models });
  else if (method === 'session/load') { say(params.sessionId, 'earlier answer'); reply({ sessionId: params.sessionId, models }); }
  else if (method === 'session/set_model') { model = params.modelId; reply({}); }
  else if (method === 'session/cancel') { if (open) write({ id: open.id, result: { stopReason: 'cancelled' } }); open = null; }
  else if (method === 'session/prompt') {
    const text = params.prompt[0].text;
    open = { id, sessionId: params.sessionId };
    if (text === 'hang') return;
    if (text === 'ask') { asked = 'perm-1'; write({ id: asked, method: 'session/request_permission', params: { sessionId: params.sessionId, toolCall: { title: 'rm file', kind: 'execute', name: 'run' }, options: [{ optionId: 'allow', name: 'Allow' }, { optionId: 'deny', name: 'Deny' }] } }); return; }
    say(params.sessionId, `echo[${model}]: ${text}`);
    reply({ stopReason: 'end_turn' }); open = null;
  } else if (id === asked && result) {
    say(open.sessionId, `permission ${result.outcome.optionId ?? result.outcome.outcome}`);
    write({ id: open.id, result: { stopReason: 'end_turn' } }); open = null; asked = null;
  } else if (id != null && method) reply({});
});
