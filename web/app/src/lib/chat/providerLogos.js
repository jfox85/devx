// Vendored brand marks; no provider image requests leave this app.
const claude = new URL('../../assets/providers/claude.svg', import.meta.url).href
const openai = new URL('../../assets/providers/openai.svg', import.meta.url).href
const gemini = new URL('../../assets/providers/gemini.svg', import.meta.url).href
const copilot = new URL('../../assets/providers/githubcopilot.svg', import.meta.url).href
const grok = new URL('../../assets/providers/grok.svg', import.meta.url).href
const openrouter = new URL('../../assets/providers/openrouter.svg', import.meta.url).href
const mistral = new URL('../../assets/providers/mistral.svg', import.meta.url).href
const groq = new URL('../../assets/providers/groq.svg', import.meta.url).href
const bedrock = new URL('../../assets/providers/bedrock.svg', import.meta.url).href
const ollama = new URL('../../assets/providers/ollama.svg', import.meta.url).href
const deepseek = new URL('../../assets/providers/deepseek.svg', import.meta.url).href
const qwen = new URL('../../assets/providers/qwen.svg', import.meta.url).href
const vercel = new URL('../../assets/providers/vercel.svg', import.meta.url).href
const cerebras = new URL('../../assets/providers/cerebras.svg', import.meta.url).href
const kimi = new URL('../../assets/providers/kimi.svg', import.meta.url).href
const minimax = new URL('../../assets/providers/minimax.svg', import.meta.url).href
const generic = new URL('../../assets/providers/generic.svg', import.meta.url).href
const logos={anthropic:claude,'anthropic-cli':claude,openai,'openai-codex':openai,'azure-openai-responses':openai,google:gemini,'google-gemini-cli':gemini,'google-antigravity':gemini,agy:gemini,'github-copilot':copilot,xai:grok,openrouter,mistral,groq,'amazon-bedrock':bedrock,ollama,deepseek,qwen,'vercel-ai-gateway':vercel,cerebras,'kimi-coding':kimi,kimi,minimax}
export const providerLogo = provider => Object.hasOwn(logos, provider) ? logos[provider] : generic
