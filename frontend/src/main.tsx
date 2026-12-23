import React from 'react';
import ReactDOM from 'react-dom/client';
import { App } from './App';
import { OperatorGate } from './components/OperatorGate';
import './index.css';

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <OperatorGate>
      <App />
    </OperatorGate>
  </React.StrictMode>,
);
