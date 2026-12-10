// Extra deterministic activity phases for the real interactive-Pi web test.
// The ordinary faux provider behavior remains intact for all other prompts.
import baseFaux from "../../piagent/testdata/faux-model.ts";
import { createFauxCore, fauxAssistantMessage, fauxThinking, fauxText, fauxToolCall } from "@earendil-works/pi-ai";
import { Type } from "typebox";

function lastUser(context: any): string {
  let text = "";
  for (const m of context.messages ?? []) {
    if (m.role === "user") text = typeof m.content === "string" ? m.content : (m.content ?? []).filter((p: any) => p.type === "text").map((p: any) => p.text).join(" ");
  }
  return text;
}

export default function (pi: any) {
  baseFaux({
    registerProvider(name: string, config: any) {
      const activity = createFauxCore({ api: config.api, provider: name, models: [{ id: "faux-1" }, { id: "faux-2" }], tokensPerSecond: 45 });
      const messagePolish = createFauxCore({ api: config.api, provider: name, models: [{ id: "faux-1" }, { id: "faux-2" }] });
      const subagents = createFauxCore({ api: config.api, provider: name, models: [{ id: "faux-1" }, { id: "faux-2" }] });
      subagents.appendResponses(Array.from({ length: 20 }, () => (context: any) => {
        const last=(context.messages || []).at(-1);
        return last?.role==='toolResult'
          ? fauxAssistantMessage("SUBAGENT_E2E parent finished; background observation continues without another parent turn.")
          : fauxAssistantMessage(fauxToolCall("subagent", { task: "Inspect the isolated foreground fixture" }), { stopReason: "toolUse" });
      }));
      const rawPolish = "## Message polish complete\n\n**Exact Markdown**, `inline code`, and [a link](https://example.com).\n\n```js\nconst message = \"" + "a-long-code-value-".repeat(40) + "\";\n```\n\n" + "Paragraph with exact whitespace and Unicode: café — Pi.\n\n".repeat(240);
      messagePolish.appendResponses(Array.from({ length: 10 }, () => () => fauxAssistantMessage(rawPolish)));
      activity.appendResponses(Array.from({ length: 20 }, () => (context: any) => {
        let tools = 0;
        for (const m of context.messages ?? []) {
          if (m.role === "user") tools = 0;
          if (m.role === "toolResult") tools++;
        }
        if (tools === 0) return fauxAssistantMessage([
          fauxThinking("ACTIVITY_PRIVATE_THOUGHT ".repeat(80)),
          fauxToolCall("activity_probe", {}),
        ], { stopReason: "toolUse" });
        return fauxAssistantMessage(fauxText("ACTIVITY_DONE " + "Visible streamed response. ".repeat(100)));
      }));
      pi.registerProvider(name, {
        ...config,
        models: config.models.map((model: any) => ({ ...model, reasoning: true, input: ["text", "image"] })),
        streamSimple(model: any, context: any, options: any) {
          if (lastUser(context).startsWith("SUBAGENT_E2E")) return subagents.streamSimple(model,context,options);
          if (lastUser(context).startsWith("MESSAGE_POLISH")) return messagePolish.streamSimple(model, context, options);
          return lastUser(context).startsWith("ACTIVITY_FULL")
            ? activity.streamSimple(model, context, options)
            : config.streamSimple(model, context, options);
        },
      });
    },
  } as any);
  // Exercise Pi's real compaction lifecycle with deterministic summary content.
  // Its summarizer uses the registered API directly, outside provider overrides.
  pi.on("session_before_compact", (event: any) => ({ compaction: {
    summary: "## Goal\nTest Pi Chat.\n## Progress\nCompleted isolated command, attachment, and history checks.",
    firstKeptEntryId: event.preparation.firstKeptEntryId,
    tokensBefore: event.preparation.tokensBefore,
  }}));
  const show = (text: string) => pi.sendMessage({ customType: "expanded-e2e", content: text, display: true });
  // Isolated stand-in for Pi's built-in MCP command: select + notify, no model turn.
  pi.registerCommand("mcp", { description: "Manage isolated MCP fixture", handler: async (args: string, ctx: any) => {
    const [action, name] = args.split(/\s+/);
    if(action !== "reconnect") { ctx.ui.notify("Use /mcp reconnect [server]", "warning"); return; }
    const selected = name || await ctx.ui.select("Choose an MCP server", ["fixture", "unavailable"]);
    if(!selected) return;
    await new Promise(resolve => setTimeout(resolve, 30));
    ctx.ui.notify(selected === "fixture" ? 'Reconnected to MCP server "fixture" (connected · 2 tools).' : 'MCP fixture reconnect failed.', selected === "fixture" ? "info" : "error");
  }});
  pi.registerCommand("notification-audit", { description: "Verify notification entries stay out of model context", handler: async (_args: string, ctx: any) => {
    const { buildSessionContext } = await import("@earendil-works/pi-coding-agent");
    const messages = buildSessionContext(ctx.sessionManager.getBranch()).messages;
    if(JSON.stringify(messages).includes('Reconnected to MCP server') || JSON.stringify(messages).includes('MCP fixture reconnect failed.')) throw new Error('Command notification leaked into model context');
    show('COMMAND_CONTEXT_EXCLUDED:true');
  }});
  pi.registerCommand("e2e-confirm", { description: "Ask an inline confirmation", handler: async (_args: string, ctx: any) => {
    const answer = await ctx.ui.confirm("Approve the preview?", "This is an isolated test question, not a real permission grant.");
    show(`CONFIRM_RESULT:${answer}`);
  }});
  pi.registerCommand("e2e-select", { description: "Ask an inline selection", handler: async (_args: string, ctx: any) => {
    const answer = await ctx.ui.select("Choose a preview style", ["Calm", "Compact", "Comfortable"]);
    show(`SELECT_RESULT:${answer ?? "skipped"}`);
  }});
  pi.registerCommand("e2e-input", { description: "Ask an inline text question", handler: async (_args: string, ctx: any) => {
    const answer = await ctx.ui.input("Name this preview", "A short name");
    show(`INPUT_RESULT:${answer ?? "skipped"}`);
  }});
  pi.registerCommand("e2e-seed-history", { description: "Prepare deterministic older history", handler: async () => {
    for (let i = 0; i < 220; i++) show(`HISTORY_ITEM_${String(i).padStart(3, "0")} — preserved older conversation`);
    pi.sendUserMessage("seeded history ready");
  }});
  pi.on("input", (event: any) => {
    if (event.text.startsWith("ATTACHMENT_E2E")) show(`ATTACHMENT_INPUT:${event.images?.length ?? 0}:${event.text.includes("fixture notes content")}`);
    return { action: "continue" };
  });
  pi.registerTool({
    name: "activity_probe",
    label: "Activity probe",
    description: "A slow local test tool for observing live activity states.",
    parameters: Type.Object({}),
    async execute(_id: string, _params: any, signal: AbortSignal, onUpdate: any) {
      onUpdate?.({ content: [{ type: "text", text: "ACTIVITY_TOOL_OUTPUT_ONLY_IN_TRANSCRIPT" }] });
      await new Promise<void>((resolve, reject) => {
        const onAbort = () => { clearTimeout(timer); reject(new Error("Activity probe stopped")); };
        const timer = setTimeout(() => { signal?.removeEventListener("abort", onAbort); resolve(); }, 4000);
        if (signal?.aborted) onAbort();
        else signal?.addEventListener("abort", onAbort, { once: true });
      });
      return { content: [{ type: "text", text: "Activity probe complete" }] };
    },
  });
}
