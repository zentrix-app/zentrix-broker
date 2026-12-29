# DESIGN.md — Zentrix Broker UI

Design decisions for the broker simulator frontend. When this file disagrees with a generic default, this file wins.

## Product

- Brand: **Zentrix Broker**, with the same logo as zentrix-frontend (`public/logo.svg`, icon in `public/favicon.svg`). Do not use any real broker's name, colours or logo.
- The UI mimics a real web trading terminal where customers trade virtual money on accounts opened with their email. Its trades, rebates and webhooks go to Zentrix.
- `/` is the customer's own terminal. `/ops` is the operator's console for every client; anything about webhooks, payouts or partners shows only there (`src/lib/mode.ts`).
- UI copy is in Vietnamese; code and identifiers are in English.

## Screens

| Screen | Layout (chosen wireframe) | File |
| --- | --- | --- |
| Clients (`/ops`) | A: grid of client cards; each account row opens the terminal | `src/components/users/UserPicker.tsx` |
| Terminal | A: 3 columns: watchlist 248px, chart + bottom panel 264px, order ticket 296px | `src/components/terminal/Terminal.tsx` |
| Terminal (< 1024px) | metrics strip, chart, positions as list rows, sticky Sell / Lot / Buy bar | same file, mobile branch |
| Personal Area, Chaos | Not redesigned yet: they keep the legacy `exness.*` palette under the new header | `src/components/personal`, `src/components/chaos` |

## Look

- Dark only (`color-scheme: dark`). No light mode.
- Flat: 1px borders, no shadows except floating layers (dropdowns, modal).
- Data-dense: body text 13px, meta text 12px (`text-xs`), prices use `.num` (tabular numbers).
- Numbers are formatted en-US: `10,248.60`.

## Tokens

Defined once in `src/index.css` (`:root`, RGB triplets) and mapped to Tailwind in `tailwind.config.js`.

| Role | Tailwind | Value |
| --- | --- | --- |
| Page background | `bg-bg` | #0F1218 |
| Surface / raised | `bg-surface`, `bg-surface-2` | #181C24, #1F2430 |
| Border | `border-line`, `border-line-strong` | #282F3D, #3B4455 |
| Text / muted | `text-fg`, `text-muted` | #EAECEF, #969EB1 |
| Accent | `bg-primary`, `text-primary-text` (text on dark) | #2563EB, #92B1F5 |
| Buy / Sell text | `text-buy`, `text-sell` | #12B39A, #FF6B7A |
| Buy / Sell buttons | `bg-buy-btn`, `bg-sell-btn` | #067A67, #C92734 (white text at ≥ 4.5:1) |
| Status | `text-ok`, `text-warn`, `text-danger` | #22C55E, #F5A524, #FF6B7A |

**Rebrand:** change the three accent lines (`--primary`, `--primary-hover`, `--primary-text`) in `src/index.css`, the logo files `public/logo.svg` and `public/favicon.svg`, and the font in `tailwind.config.js` (`fontFamily.sans`) plus the Google Fonts link in `index.html`.

## Rules for this UI

- Order sides always use the buy/sell tokens, never the accent.
- Webhook status uses one badge component (`WebhookBadge`): Đã gửi / Chờ sao kê / Lỗi <code>.
- Row actions (close ×, resend) sit in a column pinned to the right edge so they stay reachable when the table scrolls.
- The chart keeps the TradingView attribution logo (lightweight-charts licence).
- Pending orders are not supported: the "Lệnh chờ" tab stays, with an empty state that says so.
- Auto trade lives under the order ticket (`AutoTrade.tsx`). Settings are locked while the bot runs; the header shows a green "Auto trade" pill and bot positions/trades carry a "Bot" badge.
- Chaos starts with `WebhookInspector.tsx`: the live webhook URL (editable at runtime) and broker-sim's own delivery log, list on the left, request/response on the right.
