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
        streamSimple(model: any, context: any, options: any) {
          if (lastUser(context).startsWith("MESSAGE_POLISH")) return messagePolish.streamSimple(model, context, options);
          return lastUser(context).startsWith("ACTIVITY_FULL")
            ? activity.streamSimple(model, context, options)
            : config.streamSimple(model, context, options);
        },
      });
    },
  } as any);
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
