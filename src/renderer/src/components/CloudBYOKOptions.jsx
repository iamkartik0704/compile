import { useEffect, useRef, useState } from 'react'
import { requestCredits } from '../services/aiCredits'
import { availableCloudKeyProviders } from '../services/cloudWorkspace'

const passMessages = {
  insufficient_credits: 'Add Compile credits before buying the day pass.',
  payment_review: 'Cloud passes are paused while a payment is under review.',
  price_changed: 'The pass price changed. Reopen these settings to see the new price.',
  order_expired: 'That purchase request has expired. Use the current offer to buy a new pass.',
}
const formatCredits = new Intl.NumberFormat()

export default function CloudBYOKOptions({
  account, keyInput, provider, onProvider, consent, onConsent, disabled, onPassChange,
}) {
  const purchaseId = useRef(null)
  const [pass, setPass] = useState(null)
  const [pending, setPending] = useState(false)
  const [message, setMessage] = useState('')

  useEffect(() => {
    let open = true
    requestCredits({ action: 'cloud_pass_status' }, account).then(result => {
      if (open) setPass(result)
    }).catch(error => {
      if (open) setMessage(error.message)
    })
    return () => { open = false }
  }, [account])

  useEffect(() => {
    const remaining = Date.parse(pass?.expiresAt) - Date.now()
    if (!(remaining > 0)) return
    const expires = setTimeout(() => {
      setPass(previous => ({ ...previous, expiresAt: null, remaining: 0 }))
    }, remaining)
    return () => clearTimeout(expires)
  }, [pass?.expiresAt])

  const buyPass = async () => {
    if (pending || !Number.isSafeInteger(pass?.price)) return
    setPending(true)
    setMessage('')
    purchaseId.current ??= window.crypto.randomUUID()
    try {
      const result = await requestCredits({
        action: 'cloud_pass_buy', requestId: purchaseId.current, price: pass.price,
      }, account)
      if (result?.status === 'purchased' || result?.status === 'active') {
        setPass(result)
        setMessage(result.status === 'purchased' ? 'Your cloud day pass is active.' : 'Your existing day pass is active.')
        onPassChange?.()
      } else {
        setMessage(passMessages[result?.status] ?? 'Could not buy a cloud day pass.')
      }
      purchaseId.current = null
    } catch (error) {
      // A lost reply may follow a successful debit. Retry the same purchase ID.
      setMessage(error.message)
    } finally {
      setPending(false)
    }
  }

  const active = Boolean(pass?.expiresAt && Date.parse(pass.expiresAt) > Date.now())
  const { name, model, direct, private: privateWorker } = availableCloudKeyProviders[provider]
  return (
    <div className="workspace-byok-options">
      {active ? (
        <small role="status">{pass.remaining} of {pass.taskLimit} task starts remaining. Expires {new Date(pass.expiresAt).toLocaleString()}.</small>
      ) : Number.isSafeInteger(pass?.price) ? (
        <>
          <small>Up to {pass.taskLimit} task starts in {pass.durationHours} hours. A pass starts when purchased. No automatic renewal.</small>
          <button type="button" onClick={buyPass} disabled={disabled || pending}>
            {pending ? 'Buying day pass…' : `Buy day pass · ${formatCredits.format(pass.price)} Compile credits`}
          </button>
        </>
      ) : (
        <small>{passMessages[pass?.status] ?? (message ? '' : 'Checking your cloud day pass…')}</small>
      )}
      {message && <small role="status">{message}</small>}
      <label>
        Model
        <select value={provider} onChange={event => onProvider(event.target.value)}>
          {Object.entries(availableCloudKeyProviders).map(([id, option]) => (
            <option value={id} key={id}>{option.model} · {option.name}</option>
          ))}
        </select>
      </label>
      {privateWorker ? (
        <small>Your private worker uses its configured {name} key. {name} bills the project for {model} calls.</small>
      ) : (
        <>
          <label>
            {name} API key
            <input type="password" autoComplete="off" spellCheck={false} maxLength={193} ref={keyInput}
              onChange={() => { if (consent) onConsent(false) }} />
          </label>
          <small>
            {direct ? 'Use a dedicated key and set a provider spending limit if available.' : 'Use an OpenRouter inference key with a spending limit.'}
            {' '}Compile keeps the key in worker memory for this task. {name} bills your account for {model} calls.
          </small>
        </>
      )}
      <label className="workspace-background-option">
        <input type="checkbox" checked={Boolean(consent)} onChange={event => onConsent(event.target.checked)} />
        {privateWorker ? 'Send task excerpts and test output to ' + name : 'Allow Compile to use this key in the cloud for this task'}
      </label>
    </div>
  )
}
