import { createClient } from '@supabase/supabase-js'

// IMPORTANT: Replace with your actual Supabase URL and Anon Key
const supabaseUrl = import.meta.env.VITE_SUPABASE_URL || 'https://your-project.supabase.co'
const supabaseAnonKey = import.meta.env.VITE_SUPABASE_ANON_KEY || 'your-anon-key'

// Store the session and PKCE verifier through the native keyring service.
// This ensures refresh tokens are encrypted on disk and not exposed in renderer localStorage.
const secureStorageAdapter = {
  getItem: async (key) => {
    try {
      const res = await window.api.getAuthToken(key)
      return res.success ? res.value : null
    } catch (e) {
      console.error('Failed to get token:', e)
      return null
    }
  },
  setItem: async (key, value) => {
    try {
      await window.api.saveAuthToken(key, value)
    } catch (e) {
      console.error('Failed to save token:', e)
    }
  },
  removeItem: async (key) => {
    try {
      await window.api.deleteAuthToken(key)
    } catch (e) {
      console.error('Failed to delete token:', e)
    }
  }
}

export const supabase = createClient(supabaseUrl, supabaseAnonKey, {
  auth: {
    flowType: 'pkce',
    storage: secureStorageAdapter,
    autoRefreshToken: true,
    persistSession: true,
    detectSessionInUrl: false // We will handle deep links manually via the auth-callback IPC event
  }
})
