import { creditsEnabled } from './aiCredits'
import { supabase } from '../lib/supabase'

const origin = import.meta.env.VITE_COMPILE_CLOUD_WORKSPACE_URL
export const cloudWorkspaceEnabled = creditsEnabled && Boolean(origin)
export const cloudBYOKEnabled = cloudWorkspaceEnabled && import.meta.env.VITE_COMPILE_CLOUD_BYOK === 'true'
export const cloudBYOKDirectEnabled = cloudBYOKEnabled && import.meta.env.VITE_COMPILE_CLOUD_BYOK_DIRECT === 'true'
export const cloudKeyProviders = {
  openrouter: { name: 'OpenRouter', model: 'Qwen3 Coder Next' },
  'openrouter-deepseek': { name: 'OpenRouter', model: 'DeepSeek V4.1 Flash' },
  'openrouter-gemini': { name: 'OpenRouter', model: 'Google Gemini 3.5 Flash' },
  'openrouter-openai': { name: 'OpenRouter', model: 'OpenAI GPT-OSS 120B' },
  anthropic: { name: 'Anthropic', model: 'Claude Haiku 5.5', direct: true },
  groq: { name: 'Groq', model: 'GPT-OSS 20B', direct: true },
}
export const availableCloudKeyProviders = Object.fromEntries(
  Object.entries(cloudKeyProviders).filter(([, provider]) => !provider.direct || cloudBYOKDirectEnabled)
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
