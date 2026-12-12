/** @type {import('tailwindcss').Config} */
const rgb = (name) => `rgb(var(--${name}) / <alpha-value>)`;

export default {
  content: ['./index.html', './src/**/*.{js,ts,jsx,tsx}'],
  darkMode: 'class',
  theme: {
    extend: {
      // Font: change here (and the Google Fonts link in index.html).
      fontFamily: {
        sans: ['Inter', 'system-ui', 'sans-serif'],
        mono: ['"JetBrains Mono"', 'ui-monospace', 'monospace'],
      },
      colors: {
        // Role tokens; values live in src/index.css (:root).
        bg: rgb('background'),
        surface: rgb('surface'),
        'surface-2': rgb('surface-2'),
        hover: 'rgb(255 255 255 / 0.04)',
        selected: 'rgb(255 255 255 / 0.08)',
        line: rgb('border'),
        'line-strong': rgb('border-strong'),
        fg: rgb('foreground'),
        muted: rgb('muted'),
        primary: rgb('primary'),
        'primary-hover': rgb('primary-hover'),
        'primary-text': rgb('primary-text'),
        buy: rgb('buy-text'),
        sell: rgb('sell-text'),
        'buy-btn': rgb('buy-btn'),
        'sell-btn': rgb('sell-btn'),
        ok: rgb('success'),
        warn: rgb('warning'),
        danger: rgb('danger'),
        // Legacy palette, still used by Personal Area and Chaos Panel.
        exness: {
          yellow: '#FFD100',
          yellowHover: '#E5BC00',
          darkBg: '#0F1218',
          cardBg: '#181C24',
          border: '#282F3D',
          hover: '#222834',
          textMuted: '#848E9C',
          green: '#089981',
          greenHover: '#067a67',
          red: '#F23645',
          redHover: '#c92734',
        },
      },
    },
  },
  plugins: [],
};
