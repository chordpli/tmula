import { StrictMode } from 'react'
import { createRoot } from 'react-dom/client'
import { readReport, type Report } from './api'
import App from './App'
import { Saved } from './screens/Saved'
import './styles.css'

/** A saved result is this same page with the report written into it. */
const saved = document.getElementById('tmula-report')?.textContent

createRoot(document.getElementById('root')!).render(
  <StrictMode>{saved ? <Saved report={readReport(JSON.parse(saved) as Report)} /> : <App />}</StrictMode>,
)
