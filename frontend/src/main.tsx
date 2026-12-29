import React from 'react';
import ReactDOM from 'react-dom/client';
import { App } from './App';
import { OperatorGate } from './components/OperatorGate';
import { IS_OPERATOR } from './lib/mode';
import './index.css';

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    {IS_OPERATOR ? (
      <OperatorGate>
        <App />
      </OperatorGate>
    ) : (
      <App />
    )}
  </React.StrictMode>,
);
