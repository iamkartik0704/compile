export const HOSTED_MODEL = 'compile-hosted'
export const creditsEnabled = import.meta.env.VITE_COMPILE_AI_CREDITS === 'true'

export async function withHostedCredits(config = {}) {
  if (config.model !== HOSTED_MODEL) return config
  if (!creditsEnabled) throw new Error('Compile-hosted AI is unavailable in this build.')
  const { supabase } = await import('../lib/supabase')
  const { data, error } = await supabase.auth.getSession()
  if (error || !data.session?.access_token) throw new Error('Sign in to use Compile AI credits.')
  return {
    ...config,
    hosted: {
      projectURL: import.meta.env.VITE_SUPABASE_URL,
      publishableKey: import.meta.env.VITE_SUPABASE_ANON_KEY,
      accessToken: data.session.access_token,
    },
  }
}

export async function requestCredits(body, expectedOwner) {
  const { supabase } = await import('../lib/supabase')
  let headers
  if (expectedOwner) {
    const { data, error } = await supabase.auth.getSession()
    if (error || !data.session?.access_token || data.session.user.id !== expectedOwner) {
      throw new Error('Your Compile account changed. Sign in again to use the cloud pass.')
    }
    headers = { Authorization: `Bearer ${data.session.access_token}` }
  }
  const { data, error } = await supabase.functions.invoke('ai-credits', { body, headers })
  if (error) {
    const problem = await error.context?.json?.().catch(() => null)
    throw new Error(problem?.error || 'AI credits are temporarily unavailable.')
  }
  return data
}

export async function getCreditBalance() {
  const data = await requestCredits({ action: 'balance' })
  if (!Number.isSafeInteger(data?.available) || data.available < 0) throw new Error('Balance unavailable')
  return data
}
