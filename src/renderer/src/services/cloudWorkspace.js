import { creditsEnabled } from './aiCredits'
import { supabase } from '../lib/supabase'

const origin = import.meta.env.VITE_COMPILE_CLOUD_WORKSPACE_URL
export const cloudWorkspaceEnabled = creditsEnabled && Boolean(origin)
export const cloudBYOKEnabled = cloudWorkspaceEnabled && import.meta.env.VITE_COMPILE_CLOUD_BYOK === 'true'
export const cloudBYOKDirectEnabled = cloudBYOKEnabled && import.meta.env.VITE_COMPILE_CLOUD_BYOK_DIRECT === 'true'
const privateProviders = new Set((import.meta.env.VITE_COMPILE_CLOUD_PRIVATE_PROVIDERS ?? '').split(',').map(value => value.trim()))
export const cloudKeyProviders = {
  openrouter: { name: 'OpenRouter', model: 'Qwen3 Coder Next' },
  anthropic: { name: 'Anthropic', model: 'Claude Haiku 5.5', direct: true },
  groq: { name: 'Groq', model: 'Qwen 3.8 27B', direct: true },
  qwen: { name: 'Qwen', model: 'Qwen Plus', direct: true },
  mistral: { name: 'Mistral', model: 'Mistral Small 4', direct: true },
  meta: { name: 'Meta', model: 'Muse Spark 1.3', direct: true },
  nvidia: { name: 'NVIDIA', model: 'Qwen4 35B A3B', direct: true },
  huggingface: { name: 'Hugging Face', model: 'Qwen3 Coder Next', direct: true },
  custom: { name: 'Custom', model: 'Configured model', private: true },
  oss: { name: 'Open Source', model: 'Configured model', private: true },
  gemini: { name: 'Google Gemini', model: 'Gemini 3.5 Flash-Lite', private: true },
  deepseek: { name: 'DeepSeek', model: 'DeepSeek V4.1 Flash', private: true },
  openai: { name: 'OpenAI', model: 'GPT-5.4 mini', private: true },
}
export const availableCloudKeyProviders = Object.fromEntries(
  Object.entries(cloudKeyProviders).filter(([id, provider]) =>
    (!provider.direct || cloudBYOKDirectEnabled) && (!provider.private || privateProviders.has(id))
  )
)

export async function cloudWorkspace(action, { id = '', workspace = '', request = {}, byok = null, expectedOwner = null } = {}) {
  const { data, error } = await supabase.auth.getSession()
  if (error || !data.session?.access_token) throw new Error('Sign in to use cloud workspace tasks.')
  if (byok && data.session.user.id !== expectedOwner) throw new Error('Sign in to the account that approved this task.')
  return window.api.cloudWorkspaceTask(origin, data.session.access_token, action, id, workspace, {
    task: '', runner: 'node', projectDir: '', ...request
  }, byok)
}

export function localCloudTask(id) {
  try {
    return JSON.parse(localStorage.getItem('compile.cloud.task.' + id)) ?? {}
  } catch {
    return {}
  }
}

export function saveLocalCloudTask(id, details) {
  try {
    const prefix = 'compile.cloud.task.'
    for (const key of Object.keys(localStorage)) {
      if (key.startsWith(prefix) && localCloudTask(key.slice(prefix.length)).expiry < Date.now()) {
        localStorage.removeItem(key)
      }
    }
    localStorage.setItem(prefix + id, JSON.stringify({ ...details, expiry: Date.now() + 86_400_000 }))
  } catch {
    // The server keeps the job even on a device that cannot save its review mapping.
  }
}
