import { create } from 'zustand'
import { persist, createJSONStorage } from 'zustand/middleware'
import { EXTENSIONS } from '../utils/extensionRegistry'
import { activateThemeExtensions, DEFAULT_THEME, resolveThemeId } from '../utils/workbenchThemes'

export const useAppStore = create(
  persist(
    (set) => ({
      activePanel: 'explorer', // 'explorer', 'search', 'git', 'extensions', 'settings'
      activeTheme: DEFAULT_THEME,
      extensions: EXTENSIONS,
      autoSave: true,
      breakpoints: {}, // { [filePath]: number[] }
      
      setActivePanel: (panel) => set({ activePanel: panel }),
      setActiveTheme: (theme) => set(state => {
        const activeTheme = resolveThemeId(theme)
        return { activeTheme, extensions: activateThemeExtensions(state.extensions, activeTheme) }
      }),
      setAutoSave: (val) => set({ autoSave: val }),
      setBreakpoints: (file, bps) => set((state) => ({ breakpoints: { ...state.breakpoints, [file]: bps } })),
      
      toggleExtension: (id) => set((state) => {
        const themeId = state.extensions.find(ext => ext.id === id)?.themeId
        if (themeId) return { activeTheme: themeId, extensions: activateThemeExtensions(state.extensions, themeId) }
        return { extensions: state.extensions.map(ext => {
          if (ext.id === id) {
            const newEnabled = !ext.enabled
            return { ...ext, enabled: newEnabled, installed: newEnabled ? true : ext.installed }
          }
          return ext
        }) }
      })
    }),
    {
      name: 'app-storage',
      partialize: (state) => ({
        activeTheme: state.activeTheme,
        autoSave: state.autoSave,
        enabledExtensions: state.extensions.filter(e => e.enabled).map(e => e.id)
      }),
      merge: (persistedState, currentState) => {
        const activeTheme = resolveThemeId(persistedState?.activeTheme)
        const mergedExtensions = currentState.extensions.map(ext => {
          // If enabledExtensions is undefined, we use the default ext.enabled
          const isEnabled = persistedState?.enabledExtensions
            ? persistedState.enabledExtensions.includes(ext.id) 
            : ext.enabled
            
          return {
            ...ext,
            enabled: isEnabled,
            installed: isEnabled ? true : ext.installed
          }
        })
        return {
          ...currentState,
          activeTheme,
          autoSave: persistedState?.autoSave ?? currentState.autoSave,
          extensions: activateThemeExtensions(mergedExtensions, activeTheme)
        }
      }
    }
  )
)
