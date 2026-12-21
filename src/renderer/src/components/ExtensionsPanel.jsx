import React, { useState } from 'react'
import { Search, Settings, Download, Blocks } from 'lucide-react'
import { useAppStore } from '../store/appStore'
import { ThemeSwatch } from './ThemeSwatch'

export function ExtensionsPanel({ width, onOpenExtension }) {
  const [searchQuery, setSearchQuery] = useState('')
  const [activeTab, setActiveTab] = useState('installed') // 'installed' or 'explore'
  const { extensions, toggleExtension } = useAppStore()
  const query = searchQuery.toLowerCase()

  // We need to re-group using the current global extensions state
  const grouped = {}
  extensions.forEach(ext => {
    // Filter based on active tab
    if (activeTab === 'installed' && !ext.enabled && !ext.themeId) return
    
    if (!grouped[ext.category]) grouped[ext.category] = []
    grouped[ext.category].push(ext)
  })

  return (
    <aside className="sidebar extensions-panel" style={{ width: width ? `${width}px` : '260px' }}>
      <div className="sidebar-header">
        <h2>EXTENSIONS</h2>
      </div>

      <div className="extensions-tabs" style={{ display: 'flex', borderBottom: '1px solid var(--border-base)', marginBottom: '10px' }}>
        <button 
          onClick={() => setActiveTab('installed')}
          style={{ flex: 1, background: 'none', border: 'none', padding: '10px 0', cursor: 'pointer', color: activeTab === 'installed' ? 'var(--text-primary)' : 'var(--text-muted)', borderBottom: activeTab === 'installed' ? '2px solid var(--accent-color)' : '2px solid transparent', fontWeight: activeTab === 'installed' ? 'bold' : 'normal', fontSize: '12px' }}
        >
          INSTALLED
        </button>
        <button 
          onClick={() => setActiveTab('explore')}
          style={{ flex: 1, background: 'none', border: 'none', padding: '10px 0', cursor: 'pointer', color: activeTab === 'explore' ? 'var(--text-primary)' : 'var(--text-muted)', borderBottom: activeTab === 'explore' ? '2px solid var(--accent-color)' : '2px solid transparent', fontWeight: activeTab === 'explore' ? 'bold' : 'normal', fontSize: '12px' }}
        >
          EXPLORE
        </button>
      </div>

      <div className="extensions-search">
        <div className="search-input-wrapper">
          <Search size={14} className="search-icon" />
          <input 
            type="text" 
              placeholder={activeTab === 'installed' ? 'Search installed extensions' : 'Search extensions'}
            value={searchQuery}
            onChange={(e) => setSearchQuery(e.target.value)}
          />
        </div>
      </div>

      <div className="sidebar-content extensions-list" style={{ padding: '0 10px 20px 10px', overflowY: 'auto', flex: 1 }}>
        {Object.entries(grouped).map(([category, exts]) => {
          const filtered = exts.filter(e => e.name.toLowerCase().includes(query) || e.keywords?.includes(query))
          if (filtered.length === 0) return null
          
          return (
            <div key={category} className="extension-category">
              <h3 style={{ fontSize: '11px', textTransform: 'uppercase', color: 'var(--text-muted)', margin: '15px 0 10px', letterSpacing: '0.5px' }}>
                {category === 'theme' ? 'Themes' : category}
              </h3>
              
              {filtered.map(ext => ext.themeId ? (
                <div key={ext.id} className="theme-extension">
                  <ThemeSwatch colors={ext.swatches} />
                  <div className="theme-extension-info">
                    <button type="button" className="theme-extension-name" onClick={() => onOpenExtension?.(ext.id)}>{ext.name}</button>
                    <p>{ext.description}</p>
                    <button type="button" className="workbench-action" disabled={ext.enabled}
                      aria-label={ext.enabled ? `${ext.name} is active` : `Use ${ext.name}`}
                      onClick={() => toggleExtension(ext.id)}>
                      {ext.enabled ? 'Active' : 'Use theme'}
                    </button>
                  </div>
                </div>
              ) : (
                <div 
                  key={ext.id} 
                  className="extension-item" 
                  style={{ display: 'flex', gap: '10px', marginBottom: '15px', cursor: 'pointer', padding: '4px', borderRadius: '4px', transition: 'background 0.2s' }}
                  onClick={() => onOpenExtension && onOpenExtension(ext.id)}
                  onMouseEnter={(e) => e.currentTarget.style.background = 'rgba(255,255,255,0.05)'}
                  onMouseLeave={(e) => e.currentTarget.style.background = 'transparent'}
                >
                  <div className="ext-icon" style={{ width: '40px', height: '40px', backgroundColor: 'var(--bg-elevated)', borderRadius: '6px', flexShrink: 0, display: 'flex', alignItems: 'center', justifyContent: 'center' }}>
                    <Blocks size={20} color="var(--text-muted)" />
                  </div>
                  
                  <div className="ext-details" style={{ flexGrow: 1, minWidth: 0 }}>
                    <div className="ext-name" style={{ fontSize: '13px', fontWeight: 'bold', color: 'var(--text-primary)', whiteSpace: 'nowrap', overflow: 'hidden', textOverflow: 'ellipsis' }}>{ext.name}</div>
                    <div className="ext-author" style={{ fontSize: '11px', color: 'var(--text-muted)' }}>{ext.author}</div>
                    <div className="ext-desc" style={{ fontSize: '12px', color: 'var(--text-secondary)', marginTop: '4px', display: '-webkit-box', WebkitLineClamp: 2, WebkitBoxOrient: 'vertical', overflow: 'hidden' }}>{ext.description}</div>
                    
                    <div className="ext-actions" style={{ marginTop: '8px' }}>
                      {ext.enabled ? (
                        <button 
                          onClick={(e) => { e.stopPropagation(); toggleExtension(ext.id); }}
                          style={{ background: 'var(--bg-elevated)', color: 'var(--text-primary)', border: '1px solid var(--border-base)', padding: '4px 10px', borderRadius: '4px', fontSize: '11px', cursor: 'pointer', display: 'flex', alignItems: 'center', gap: '4px' }}
                        >
                          <Settings size={12} /> Manage
                        </button>
                      ) : (
                        <button 
                          onClick={(e) => { e.stopPropagation(); toggleExtension(ext.id); }}
                          style={{ background: 'var(--accent-color)', color: 'var(--accent-text)', border: 'none', padding: '4px 10px', borderRadius: '4px', fontSize: '11px', cursor: 'pointer', display: 'flex', alignItems: 'center', gap: '4px' }}
                        >
                          <Download size={12} /> Install
                        </button>
                      )}
                    </div>
                  </div>
                </div>
              ))}
            </div>
          )
        })}
      </div>
    </aside>
  )
}
