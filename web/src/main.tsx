import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { App } from './App';
import { ensureTemporal } from './lib/dates';
import { initGlobalFormValidation } from './lib/formValidation';
import './styles/app.css';

async function start() {
  await ensureTemporal();
  const rootElement = document.getElementById('root');
  if (!rootElement) {
    throw new Error('Root element #root not found');
  }
  initGlobalFormValidation();
  createRoot(rootElement).render(
    <StrictMode>
      <App />
    </StrictMode>,
  );
}

void start();
