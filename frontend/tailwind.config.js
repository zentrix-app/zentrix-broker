/** @type {import('tailwindcss').Config} */
export default {
  content: ['./index.html', './src/**/*.{js,ts,jsx,tsx}'],
  darkMode: 'class',
  theme: {
    extend: {
      colors: {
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
