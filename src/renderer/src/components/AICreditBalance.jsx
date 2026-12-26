import { useCallback, useEffect, useState } from 'react'
import { useAuthStore } from '../store/authStore'
import { getCreditBalance, requestCredits } from '../services/aiCredits'
import './aiCreditBalance.css'

const rupees = new Intl.NumberFormat('en-IN', {
  style: 'currency', currency: 'INR', maximumFractionDigits: 2,
})

function openCheckout(address) {
  const url = new URL(address)
  if (url.origin !== 'https://rzp.io' || url.username || url.password) throw new Error('Invalid Razorpay checkout address.')
  return window.api.openUrl(url.href)
}

function StarterCoupon({ refreshBalance }) {
  const [code, setCode] = useState('')
  const [pending, setPending] = useState(false)
  const [notice, setNotice] = useState('')
  const [error, setError] = useState('')

  const redeem = async (event) => {
    event.preventDefault()
    if (pending || !code.trim()) return
    setPending(true)
    setError('')
    try {
      const result = await requestCredits({ action: 'redeem_starter', code: code.trim() })
      setCode('')
      setNotice(result.status === 'already_redeemed'
        ? 'This account has already redeemed the Starter coupon.'
        : `${result.tokens.toLocaleString()} tokens added to your balance.`)
      refreshBalance()
    } catch (err) {
      setError(err.message)
    } finally {
      setPending(false)
    }
  }

  return (
    <form className="ai-credit-coupon" onSubmit={redeem}>
      <label htmlFor="starter-coupon">Starter coupon</label>
      <small>One free Starter pack per account.</small>
      <div className="ai-credit-coupon-entry">
        <input id="starter-coupon" value={code} onChange={event => setCode(event.target.value)}
          autoComplete="off" spellCheck={false} maxLength={32} disabled={pending || !!notice} />
        <button type="submit" disabled={pending || !code.trim() || !!notice}>
          {pending ? 'Redeeming…' : 'Redeem'}
        </button>
      </div>
      {notice && <small role="status">{notice}</small>}
      {error && <small className="ai-credit-error" role="alert">{error}</small>}
    </form>
  )
}

function CreditShop({ refreshBalance, starterCouponEnabled }) {
  const [open, setOpen] = useState(false)
  const [shop, setShop] = useState(null)
  const [catalogError, setCatalogError] = useState(false)
  const [buying, setBuying] = useState('')
  const [error, setError] = useState('')
  const [revision, setRevision] = useState(0)

  useEffect(() => {
    if (!open) return
    let active = true
    const load = async () => {
      try {
        const catalog = await requestCredits({ action: 'shop' })
        if (!active) return
        setShop(catalog)
        setCatalogError(false)
      } catch {
        if (active) setCatalogError(true)
      }
    }
    void load()
    const timer = setInterval(load, 10_000)
    return () => { active = false; clearInterval(timer) }
  }, [open, revision])

  const completed = shop?.orders.filter(order => order.paid_at)
    .map(order => `${order.id}:${order.credited}`).join(',')
  useEffect(() => {
    if (completed) refreshBalance()
  }, [completed, refreshBalance])

  const buy = async (code) => {
    setBuying(code)
    setError('')
    try {
      const { url } = await requestCredits({ action: 'checkout', pack: code })
      await openCheckout(url)
    } catch (err) {
      setError(err.message)
    } finally {
      setRevision(previous => previous + 1)
      setBuying('')
    }
  }
  const resume = async (url) => {
    try { await openCheckout(url) } catch (err) { setError(err.message) }
  }

  return (
    <details className="ai-credit-shop" onToggle={event => setOpen(event.currentTarget.open)}>
      <summary>Get tokens</summary>
      {open && (
        <div className="ai-credit-packs">
          {shop?.mode && <small>One-time packs. Checkout opens in your browser.</small>}
          {catalogError && <small className="ai-credit-error" role="status">Couldn’t load token packs. Retrying…</small>}
          {!shop && !catalogError && <small role="status">Checking available packs…</small>}
          {shop?.paymentReview && (
            <small className="ai-credit-error" role="status">
              Checkout and Compile-hosted AI are paused while a payment is under review.
            </small>
          )}
          {shop?.mode && shop.checkoutEnabled === false && !shop.paymentReview && (
            <small role="status">New purchases are paused.</small>
          )}
          {shop?.packs.map(pack => (
            <div key={pack.code} className="ai-credit-pack">
              <div><strong>{pack.label}</strong><small>{pack.tokens.toLocaleString()} tokens</small></div>
              <button type="button" onClick={() => buy(pack.code)}
                disabled={!!buying || shop.paymentReview || shop.checkoutEnabled === false}>
                {buying === pack.code ? 'Opening…' : `Buy for ${rupees.format(pack.paise / 100)}`}
              </button>
            </div>
          ))}
          {shop?.mode === 'test' && <small>Test checkout. Test payments don’t add spendable credits.</small>}
          {starterCouponEnabled && !shop?.paymentReview && <StarterCoupon refreshBalance={refreshBalance} />}
          {shop?.orders.map(order => order.payment_review ? (
            <small key={order.id} role="status">Payment under review · {rupees.format(order.amount / 100)}</small>
          ) : order.provider_refunded_amount > 0 ? (
            <small key={order.id} role="status">Refunded · {rupees.format(order.provider_refunded_amount / 100)}</small>
          ) : order.paid_at ? (
            <small key={order.id} role="status">
              {order.mode === 'test' ? 'Test payment confirmed' : order.credited === false
                ? 'Payment confirmed · awaiting credits' : `${order.tokens.toLocaleString()} tokens added`}
            </small>
          ) : order.link_url ? (
            <div key={order.id} className="ai-credit-pack">
              <small>Awaiting payment · {rupees.format(order.amount / 100)}</small>
              <button type="button" onClick={() => resume(order.link_url)}>Resume checkout</button>
            </div>
          ) : null)}
          {error && <small className="ai-credit-error" role="alert">{error}</small>}
        </div>
      )}
    </details>
  )
}

function CreditAccount({ busy, walletRevision }) {
  const [balance, setBalance] = useState(null)
  const [revision, setRevision] = useState(0)
  const [balanceError, setBalanceError] = useState(false)
  const refreshBalance = useCallback(() => setRevision(previous => previous + 1), [])

  useEffect(() => {
    if (busy) return
    let active = true
    getCreditBalance().then(
      data => {
        if (!active) return
        setBalance(data)
        setBalanceError(false)
      },
      () => { if (active) setBalanceError(true) },
    )
    return () => { active = false }
  }, [busy, revision, walletRevision])

  return (
    <div className="ai-credit-account">
      <div className="ai-credit-balance" role="status">
        <strong>AI credits</strong>
        <span>{balanceError ? 'Balance unavailable' : balance
          ? `${balance.available.toLocaleString()} tokens available` : 'Checking balance…'}</span>
      </div>
      {(balance?.checkoutMode || balance?.starterCouponEnabled) && (
        <CreditShop refreshBalance={refreshBalance} starterCouponEnabled={balance.starterCouponEnabled} />
      )}
    </div>
  )
}

export function AICreditBalance({ busy, walletRevision }) {
  const userId = useAuthStore(state => state.user?.id)
  return userId ? <CreditAccount key={userId} busy={busy} walletRevision={walletRevision} /> : (
    <div className="ai-credit-balance" role="status">
      <strong>AI credits</strong>
      <span>Sign in to use credits</span>
    </div>
  )
}
