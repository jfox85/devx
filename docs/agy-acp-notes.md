# agy ACP notes (agy 1.6.0, observed 2026-12-17)

`agy acp` speaks ACP: newline-delimited JSON-RPC 2.0 over stdio. Raw transcripts
came from /tmp/acp-capture.mjs and /tmp/acp-load.mjs.

## Handshake
- `initialize {protocolVersion:1, clientCapabilities:{fs:{readTextFile:false,writeTextFile:false}, terminal:false}}`
  -> `agentCapabilities.loadSession=true`, `promptCapabilities {image, audio, embeddedContext}`,
  `sessionCapabilities {resume, close, load, list, additionalDirectories, fork}`, `authMethods` (oauth-personal, ...).
- `session/new {cwd, mcpServers:[]}` -> `{sessionId, models{currentModelId, availableModels[19]},
  modes{currentModeId:'default', availableModes:[default, accept-edits, auto, plan]},
  configOptions:[model(select), thought_level(select low|medium|high|xhigh), mode(select)]}`.
- `session/list {cwd}` -> `{sessions:[{sessionId, cwd, title, updatedAt}]}`. It includes conversations
  started by the TUI, so the chat can attach to the conversation `devx agy -c` continues.
  `session/list {}` lists every conversation.
- `session/load {sessionId, cwd, mcpServers}` replays the history as `session/update` notifications
  (`user_message_chunk`, `tool_call` with final status, `agent_message_chunk`, ...) and then returns
  the same shape as `session/new`. Took about 2.3s for a short conversation. `session/resume` returns
  that shape without a replay.

## Turn
- `session/prompt {sessionId, prompt:[{type:'text',text}|{type:'image',...}]}` resolves at turn end:
  `{stopReason:'end_turn'|'cancelled', usage{inputTokens, outputTokens, cachedReadTokens, thoughtTokens, totalTokens}}`.
- Notifications are `session/update {sessionId, update:{sessionUpdate:<kind>, ...}}` with these kinds:
  - `available_commands_update {availableCommands:[{name, description}]}` (goal, compact, schedule, ...)
  - `usage_update {used, size, _meta.antigravity.turnUsage}`: context-window use.
  - `session_info_update {title}`
  - `agent_message_chunk {content:{type:'text',text}, messageId}`: streamed text.
  - `agent_thought_chunk`: thinking. This is per spec; it wasn't seen in the probe.
  - `tool_call {toolCallId, name, args, status:'in_progress'|'pending', kind:'read'|'execute'|'edit'|..., title, locations[{path}], rawInput}`
  - `tool_call_update` (same fields), with `status:'completed'|'failed'`, `content:[{type:'content', content:{type:'text',text}}]` and `rawOutput`.
  - `user_message_chunk`: only during a load replay.
- Permission: the agent sends a *request* `session/request_permission {sessionId, toolCall{...}, options:[{optionId:'allow',kind:'allow_once'},{optionId:'deny',kind:'reject_once'}]}`.
  The client replies `{outcome:{outcome:'selected', optionId}}`; a reply of `{outcome:{outcome:'cancelled'}}` is also allowed. The tool is set to `status:'pending'` while it waits.
- Cancel: the client sends the notification `session/cancel {sessionId}`, and the pending prompt then resolves with `stopReason:'cancelled'`.
- Steer: a second `session/prompt` during a turn joins that turn (seen in 1.6.4). The first request returns `end_turn` at once, although the work goes on; the second resolves when the turn really ends. agy finishes the tool call it is running, then acts on the new message (in one run it started one more tool call first). `session/cancel` then cancels the open request. A replay shows the steer as an ordinary user message. agy has no queue of its own, so the bridge holds queued messages and sends one after each turn; it saves them in `~/.config/devx/pi-chat/agy-queues/`.
- Mode and model: `session/set_mode {sessionId, modeId}` and `session/set_model {sessionId, modelId}` both return `{}` and emit `current_mode_update` / `config_option_update`. `session/set_config_option {sessionId, configId, value}` also works (model, thought_level, mode). Slash commands such as `/compact` are sent as prompt text.
- `session/load` does not restore the conversation's model: it reports the default again (seen in 1.6.4). The bridge remembers each conversation's chosen model in `~/.config/devx/pi-chat/agy-models/` and sets it again.
- Agent-initiated requests we don't support (fs, terminal) should get a JSON-RPC error -32601.
