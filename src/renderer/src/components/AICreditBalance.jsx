import { useEffect, useState } from 'react'
import { useAuthStore } from '../store/authStore'
import { getCreditBalance } from '../services/aiCredits'
import './aiCreditBalance.css'

export function AICreditBalance({ busy }) {
  const userId = useAuthStore(state => state.user?.id)
  const [balance, setBalance] = useState(null)

  useEffect(() => {
    if (!userId || busy) return
    let active = true
    getCreditBalance().then(
      available => { if (active) setBalance({ userId, available }) },
      () => { if (active) setBalance({ userId, error: true }) },
    )
    return () => { active = false }
  }, [userId, busy])

  const current = balance?.userId === userId ? balance : null
  return (
    <div className="ai-credit-balance" role="status">
      <strong>AI credits</strong>
      <span>
        {!userId ? 'Sign in to use credits' : current?.error ? 'Balance unavailable'
          : current ? `${current.available.toLocaleString()} tokens available` : 'Checking balance…'}
      </span>
    </div>
  )
}
