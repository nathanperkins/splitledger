import { StrictMode } from 'react';
import { createRoot } from 'react-dom/client';
import { App } from './App';
import { ensureTemporal } from './lib/dates';
import { initGlobalFormValidation } from './lib/formValidation';
import './styles/app.css';

function registerServiceWorker() {
  if (typeof window === 'undefined' || !('serviceWorker' in navigator)) {
    return;
  }
  const doRegister = () => {
    navigator.serviceWorker.register('/sw.js').catch(() => {
      // Service worker registration is progressive enhancement; never block app load.
    });
  };
  if (document.readyState === 'complete') {
    doRegister();
    return;
  }
  window.addEventListener('load', doRegister, { once: true });
}

async function start() {
  await ensureTemporal();
  const rootElement = document.getElementById('root');
  if (!rootElement) {
    throw new Error('Root element #root not found');
  }
  initGlobalFormValidation();
  registerServiceWorker();
  createRoot(rootElement).render(
    <StrictMode>
      <App />
    </StrictMode>,
  );
}

void start();
