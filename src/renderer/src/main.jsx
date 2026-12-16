import React from 'react'
import ReactDOM from 'react-dom/client'
import { installWailsApiBridge } from './services/wailsApiBridge' // [M4 ADDED]
// the above import m,ust be above the app import so that there is not issue with the getAuthToken Timing 
import App from './App'
import './assets/main.css'

// [M4 ADDED] Populate window.api via Wails v3 bindings before React renders App
installWailsApiBridge()

ReactDOM.createRoot(document.getElementById('root')).render(
  <React.StrictMode>
    <App />
  </React.StrictMode>
)