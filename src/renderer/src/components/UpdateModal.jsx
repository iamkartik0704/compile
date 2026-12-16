import React, { useState, useEffect } from 'react'

const UpdateModal = () => {
  const [updateURL, setUpdateURL] = useState('')

  useEffect(() => {
    const unsubscribe = window.api?.onUpdateAvailable?.(setUpdateURL)
    window.api?.checkForUpdates?.().catch(() => {})
    return unsubscribe
  }, [])

  if (!updateURL) return null

  const handleDownload = async () => {
    try {
      await window.api.openUrl(updateURL)
      setUpdateURL('')
    } catch {
      window.dispatchEvent(new CustomEvent('show-toast', {
        detail: { message: 'Could not open the release in your browser.', type: 'error' }
      }))
    }
  }

  return (
    <div style={overlayStyle}>
      <div style={modalStyle}>
        <div style={iconContainerStyle}>
          <svg width="48" height="48" viewBox="0 0 24 24" fill="none" stroke="var(--accent-blue, #007acc)" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round">
            <path d="M21 15v4a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2v-4"></path>
            <polyline points="7 10 12 15 17 10"></polyline>
            <line x1="12" y1="15" x2="12" y2="3"></line>
          </svg>
        </div>
        
        <h2 style={titleStyle}>Update Available</h2>
        <p style={messageStyle}>
          A new version of comπle Editor is available on GitHub.
        </p>

        <div style={buttonContainerStyle}>
          <button 
            style={secondaryButtonStyle} 
            onClick={() => setUpdateURL('')}
            onMouseOver={(e) => e.currentTarget.style.backgroundColor = 'var(--bg-hover, #2a2a2a)'}
            onMouseOut={(e) => e.currentTarget.style.backgroundColor = 'transparent'}
          >
            Later
          </button>
          <button 
            style={primaryButtonStyle} 
            onClick={handleDownload}
            onMouseOver={(e) => e.currentTarget.style.filter = 'brightness(1.1)'}
            onMouseOut={(e) => e.currentTarget.style.filter = 'brightness(1)'}
          >
            Open Release Download
          </button>
        </div>
      </div>
    </div>
  )
}

const overlayStyle = {
  position: 'fixed',
  top: 0,
  left: 0,
  right: 0,
  bottom: 0,
  backgroundColor: 'rgba(0, 0, 0, 0.6)',
  backdropFilter: 'blur(4px)',
  display: 'flex',
  justifyContent: 'center',
  alignItems: 'center',
  zIndex: 9999,
  animation: 'fadeIn 0.2s ease-out'
}

const modalStyle = {
  backgroundColor: 'var(--bg-surface, #1e1e1e)',
  border: '1px solid var(--border-base, #333)',
  borderRadius: '12px',
  padding: '32px',
  width: '100%',
  maxWidth: '400px',
  boxShadow: '0 10px 30px rgba(0,0,0,0.5)',
  display: 'flex',
  flexDirection: 'column',
  alignItems: 'center',
  textAlign: 'center'
}

const iconContainerStyle = {
  backgroundColor: 'var(--bg-elevated, #2a2a2a)',
  borderRadius: '50%',
  width: '80px',
  height: '80px',
  display: 'flex',
  justifyContent: 'center',
  alignItems: 'center',
  marginBottom: '20px',
  boxShadow: 'inset 0 2px 4px rgba(0,0,0,0.2)'
}

const titleStyle = {
  margin: '0 0 12px 0',
  color: 'var(--text-primary, #fff)',
  fontSize: '1.25rem',
  fontWeight: '600'
}

const messageStyle = {
  margin: '0 0 28px 0',
  color: 'var(--text-secondary, #aaa)',
  fontSize: '0.95rem',
  lineHeight: '1.5'
}

const buttonContainerStyle = {
  display: 'flex',
  gap: '12px',
  width: '100%',
  justifyContent: 'flex-end'
}

const buttonBase = {
  padding: '10px 20px',
  borderRadius: '6px',
  fontSize: '0.9rem',
  fontWeight: '500',
  cursor: 'pointer',
  border: 'none',
  transition: 'all 0.15s ease'
}

const primaryButtonStyle = {
  ...buttonBase,
  backgroundColor: 'var(--accent-blue, #007acc)',
  color: 'var(--bg-deep, #fff)',
  flex: 1
}

const secondaryButtonStyle = {
  ...buttonBase,
  backgroundColor: 'transparent',
  border: '1px solid var(--border-base, #444)',
  color: 'var(--text-secondary, #ccc)',
  flex: 1
}

export default UpdateModal
