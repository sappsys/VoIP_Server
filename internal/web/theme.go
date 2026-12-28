package web

// baseCSS is shared by all pages. Its colours come from lookCSS, which goes before it.
// Everything is self-contained: a PBX often has no internet access, so no fonts,
// images or styles are loaded from elsewhere.
const baseCSS = `
:root {
  --ease: cubic-bezier(.3, .7, .2, 1);
  --font: system-ui, "Segoe UI Variable", "Segoe UI", Roboto, "Helvetica Neue", sans-serif;
}
* { box-sizing: border-box; }
html { -webkit-text-size-adjust: 100%; scroll-behavior: smooth; scroll-padding-top: 9.5rem; }
body {
  margin: 0;
  min-height: 100vh;
  font-family: var(--font);
  font-size: 15px;
  line-height: 1.5;
  color: var(--text);
  background: radial-gradient(1100px 520px at 50% -180px, var(--bg-glow), transparent 70%) no-repeat, var(--bg);
  -webkit-font-smoothing: antialiased;
  -moz-osx-font-smoothing: grayscale;
}
:focus-visible { outline: 3px solid var(--ring); outline-offset: 2px; }
input, select, textarea {
  width: 100%;
  min-height: 42px;
  padding: .55rem .85rem;
  font: inherit;
  color: var(--text);
  background: var(--surface-2);
  border: 1px solid var(--line-strong);
  border-radius: var(--radius-sm);
  transition: border-color .18s var(--ease), box-shadow .18s var(--ease), background .18s var(--ease);
}
input::placeholder, textarea::placeholder { color: var(--muted); opacity: .8; }
input:focus, select:focus, textarea:focus {
  outline: none;
  background: var(--surface);
  border-color: var(--accent-solid);
  box-shadow: 0 0 0 4px var(--ring);
}
button {
  appearance: none;
  border: 0;
  border-radius: 999px;
  min-height: 42px;
  padding: .55rem 1.3rem;
  font: inherit;
  font-weight: 600;
  color: var(--on-accent);
  background: var(--accent-solid);
  cursor: pointer;
  transition: background .18s var(--ease), transform .18s var(--ease);
}
button:hover { background: var(--accent-solid-hover); }
button:active { transform: scale(.97); }
.error {
  margin: 0 0 1rem;
  padding: .7rem 1rem;
  color: var(--error);
  background: var(--error-soft);
  border-radius: var(--radius-sm);
}
@media (prefers-reduced-motion: reduce) {
  *, *::before, *::after { transition: none !important; animation: none !important; scroll-behavior: auto !important; }
}
`

const themeCSS = baseCSS + `
a { color: var(--accent); text-decoration: none; }
a:hover { text-decoration: underline; text-underline-offset: 3px; }

/* Navigation */
.topbar {
  position: sticky;
  top: 0;
  z-index: 10;
  background: var(--bar);
  border-bottom: 1px solid var(--line);
  -webkit-backdrop-filter: saturate(180%) blur(20px);
  backdrop-filter: saturate(180%) blur(20px);
}
.topbar-inner, .page {
  width: 100%;
  max-width: 1360px;
  margin: 0 auto;
  padding-left: max(1.5rem, env(safe-area-inset-left));
  padding-right: max(1.5rem, env(safe-area-inset-right));
}
.topbar-inner {
  display: flex;
  align-items: center;
  flex-wrap: wrap;
  gap: .5rem 1rem;
  padding-top: calc(.7rem + env(safe-area-inset-top));
  padding-bottom: .6rem;
}
.topbar-brand { display: flex; align-items: center; gap: .7rem; flex: none; }
.brand-icon { display: block; width: 34px; height: 34px; }
.topbar-brand strong { display: block; font-size: 1rem; font-weight: 650; letter-spacing: -.015em; line-height: 1.2; }
.topbar-brand .sub { display: block; color: var(--muted); font-size: .74rem; line-height: 1.3; }
.topbar-nav {
  display: flex;
  align-items: center;
  gap: .15rem;
  order: 3;
  flex-wrap: wrap;
  width: 100%;
  min-width: 0;
  overflow-x: auto;
  scrollbar-width: none;
}
.topbar-nav::-webkit-scrollbar { display: none; }
.topbar-nav a {
  flex: none;
  padding: .42rem .68rem;
  border-radius: 999px;
  color: var(--muted);
  font-size: .88rem;
  font-weight: 500;
  transition: background .18s var(--ease), color .18s var(--ease);
}
.topbar-nav a:hover { color: var(--text); background: var(--fill); text-decoration: none; }
.topbar-nav a[aria-current] { color: var(--accent); background: var(--accent-soft); font-weight: 600; }
.topbar-nav a:focus-visible { outline-offset: -3px; }
.topbar-logout { flex: none; margin: 0; }
.mode-form { margin-left: auto !important; }
.btn-signout { min-height: 34px; padding: .3rem .95rem; font-size: .85rem; color: var(--text); background: var(--fill); }
.btn-signout:hover { background: var(--fill-hover); }

/* Page */
.page { display: flex; flex-direction: column; gap: 1.5rem; padding-top: 2.5rem; padding-bottom: 4rem; }
.page-header h1, .page > h1 {
  margin: 0;
  font-size: clamp(1.9rem, 1.5rem + 1.6vw, 2.6rem);
  font-weight: 700;
  letter-spacing: -.035em;
  line-height: 1.1;
}
.page-lead, .page > p { margin: .6rem 0 0; color: var(--muted); font-size: 1.02rem; max-width: 68ch; text-wrap: pretty; }
.panel {
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--radius);
  box-shadow: var(--shadow);
  overflow: hidden;
}
.panel-head { padding: 1.35rem 1.5rem 0; }
.panel-head h2, .page h2, section h2 { margin: 0; font-size: 1.18rem; font-weight: 650; letter-spacing: -.02em; }
.panel-body { padding: 1.15rem 1.5rem 1.5rem; }
.panel-body > :first-child { margin-top: 0; }
.panel-body > :last-child { margin-bottom: 0; }

/* Totals stand on the page by themselves, not in a box of boxes. */
.panel:has(> .panel-body > .stat-grid) { background: none; border: 0; box-shadow: none; border-radius: 0; overflow: visible; }
.panel-body:has(> .stat-grid) { padding: 0; }
.stat-grid { display: grid; grid-template-columns: repeat(auto-fit, minmax(165px, 1fr)); gap: 1rem; }
.stat-card {
  display: flex;
  flex-direction: column;
  justify-content: space-between;
  gap: .5rem;
  min-width: 0;
  padding: 1.1rem 1.25rem;
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: var(--radius);
  box-shadow: var(--shadow);
}
.stat-label { color: var(--muted); font-size: .84rem; font-weight: 500; }
.stat-value {
  font-size: 1.9rem;
  font-weight: 650;
  letter-spacing: -.035em;
  line-height: 1.15;
  font-variant-numeric: tabular-nums;
  overflow-wrap: anywhere;
}
.stat-text .stat-value { font-size: .97rem; letter-spacing: -.015em; line-height: 1.75; }

/* Tables run to the edges of their panel. */
.table-wrap { overflow-x: auto; margin: 0 -1.5rem; }
.table-wrap:last-child { margin-bottom: -1.5rem; }
* + .table-wrap { margin-top: .9rem; }
table { width: 100%; border-collapse: collapse; font-variant-numeric: tabular-nums; }
th, td { padding: .8rem .75rem; text-align: left; vertical-align: middle; font-size: .9rem; border-top: 1px solid var(--line); }
th { padding-top: .5rem; padding-bottom: .6rem; border-top: 0; color: var(--muted); font-size: .8rem; font-weight: 550; white-space: nowrap; }
th:first-child, td:first-child { padding-left: 1.5rem; }
th:last-child, td:last-child { padding-right: 1.5rem; }
tbody tr { transition: background .18s var(--ease); }
tbody tr:hover { background: var(--surface-2); }
.subform-row:hover { background: none; }
.subform-row td { border-top: 0; padding-top: 0; padding-bottom: 1.1rem; }
.cell-detail { color: var(--muted); font-size: .85rem; }

/* Forms */
.form-stack { display: grid; grid-template-columns: repeat(auto-fit, minmax(230px, 1fr)); gap: 1.15rem 1.25rem; align-items: end; }
.form-stack .field { display: flex; flex-direction: column; gap: .4rem; min-width: 0; }
.form-stack .field label, .form-stack > label { font-size: .85rem; font-weight: 550; }
.form-stack .form-actions, .form-stack .check-field { grid-column: 1 / -1; }
.form-actions { display: flex; flex-wrap: wrap; gap: .7rem; align-items: center; }
.stack-form { display: flex; flex-direction: column; align-items: flex-start; gap: .9rem; margin-top: 1.1rem; }
.stack-form p { margin: .3rem 0 0; }
.stack-form input[type="file"] { max-width: 460px; }
.inline-form { display: inline-flex; margin: 0; }
.row-actions { display: flex; flex-wrap: nowrap; gap: .5rem; align-items: center; white-space: nowrap; }
.inline-form-row { display: flex; flex-wrap: wrap; gap: .6rem .8rem; align-items: flex-end; margin: 0; }
.inline-form-row label { display: flex; flex-direction: column; gap: .25rem; flex: 1 1 170px; max-width: 260px; color: var(--muted); font-size: .8rem; }
.inline-form-row label input, .inline-form-row label select { width: 100%; max-width: none; flex: none; }
.form-heading { grid-column: 1 / -1; display: flex; flex-wrap: wrap; gap: .2rem .8rem; align-items: baseline; margin: .9rem 0 0; font-size: 1rem; font-weight: 650; }
.form-heading .cell-detail { font-weight: 400; }
.greeting { display: flex; flex-wrap: wrap; gap: .8rem; align-items: center; }
.greeting-form, .status-meta + .form-stack { margin-top: 1.4rem; }
.pager { display: flex; flex-wrap: wrap; gap: .6rem; align-items: center; }
.alert-banner { margin: 0; }
.alert-banner a { font-weight: 600; }
.inline-form-row input, .inline-form-row select { width: auto; min-width: 150px; max-width: 260px; flex: 1 1 150px; min-height: 36px; padding: .35rem .75rem; font-size: .88rem; }
/* All extensions: there is no target to enter. */
/* A destination: its kind, then the one of that kind, or a box for another number.
   Only the second dropdown of the kind chosen is shown. */
.dest { display: flex; flex-direction: column; gap: .4rem; min-width: 0; }
.dest > .dest-item, .dest > .dest-other { display: none; }
/* Their labels stay in line whichever second dropdown is showing. */
.form-stack:has(.dest) { align-items: start; }
.dest:has(> .dest-kind option[value="ext"]:checked) > .dest-ext,
.dest:has(> .dest-kind option[value="group"]:checked) > .dest-group,
.dest:has(> .dest-kind option[value="menu"]:checked) > .dest-menu,
.dest:has(> .dest-kind option[value="conf"]:checked) > .dest-conf,
.dest:has(> .dest-kind option[value="vm"]:checked) > .dest-vm,
.dest:has(> .dest-kind option[value="other"]:checked) > .dest-other { display: block; }
.check-field { display: flex; width: fit-content; align-items: center; gap: .75rem; font-size: .93rem; cursor: pointer; }
input[type="checkbox"] {
  appearance: none;
  flex: none;
  position: relative;
  width: 46px;
  height: 28px;
  min-height: 0;
  margin: 0;
  padding: 0;
  border: 0;
  border-radius: 999px;
  background: var(--switch-off);
  cursor: pointer;
  transition: background .22s var(--ease);
}
input[type="checkbox"]::after {
  content: "";
  position: absolute;
  top: 2px;
  left: 2px;
  width: 24px;
  height: 24px;
  border-radius: 50%;
  background: var(--knob);
  box-shadow: 0 1px 4px rgba(0, 0, 0, .28);
  transition: transform .22s var(--ease);
}
input[type="checkbox"]:checked { background: var(--accent-solid); }
input[type="checkbox"]:checked::after { transform: translateX(18px); background: var(--on-accent); }
input[type="file"] { padding: .4rem; }
input[type="file"]::file-selector-button {
  margin-right: .8rem;
  padding: .35rem .9rem;
  border: 0;
  border-radius: 999px;
  font: inherit;
  font-weight: 600;
  color: var(--text);
  background: var(--fill);
  cursor: pointer;
}
.btn-secondary, .btn-danger {
  display: inline-flex;
  align-items: center;
  justify-content: center;
  min-height: 42px;
  padding: .55rem 1.3rem;
  border-radius: 999px;
  font-weight: 600;
  transition: background .18s var(--ease), transform .18s var(--ease);
}
.btn-secondary { color: var(--text); background: var(--fill); }
.btn-secondary:hover { background: var(--fill-hover); text-decoration: none; }
.btn-danger { color: var(--error); background: var(--error-soft); }
.btn-danger:hover { color: #fff; background: #cf2f36; }
.btn-sm { min-height: 32px; padding: .25rem .9rem; font-size: .84rem; }

/* Settings */
input[type="file"] { min-width: min(420px, 100%); }
.mode-form { flex: none; margin: 0; }
.mode-form select { width: auto; min-height: 34px; padding: .2rem .5rem .2rem .8rem; border: 0; border-radius: 999px; font-size: .85rem; font-weight: 600; background: var(--fill); cursor: pointer; }
.mode-form noscript button { min-height: 34px; padding: .2rem .8rem; }
.theme-grid { grid-column: 1 / -1; display: grid; grid-template-columns: repeat(auto-fill, minmax(min(160px, 45%), 1fr)); gap: 1rem; margin: 0; padding: 0; border: 0; min-width: 0; }
.theme-grid legend { padding: 0; margin-bottom: .6rem; font-size: .85rem; font-weight: 550; }
.theme-card { display: block; cursor: pointer; }
.theme-card input { position: absolute; width: 1px; height: 1px; min-height: 0; opacity: 0; }
.theme-swatch { display: grid; grid-template-columns: 1fr 1fr; height: 104px; overflow: hidden; border-radius: 14px; box-shadow: 0 0 0 1px var(--line-strong); transition: box-shadow .18s var(--ease); }
.theme-swatch > span { display: flex; flex-direction: column; justify-content: center; gap: 7px; padding: 0 14px; }
.theme-swatch i { display: block; height: 30px; border-radius: 8px; }
.theme-swatch b { display: block; width: 62%; height: 14px; border-radius: 99px; }
.theme-card:hover .theme-swatch { box-shadow: 0 0 0 2px var(--line-strong); }
.theme-card input:checked + .theme-swatch { box-shadow: 0 0 0 3px var(--accent-solid); }
.theme-card input:focus-visible + .theme-swatch { outline: 3px solid var(--ring); outline-offset: 5px; }
.theme-name { display: block; margin-top: .6rem; font-weight: 600; }
.theme-about { display: block; color: var(--muted); font-size: .84rem; }
.moh-order { display: flex; align-items: center; gap: .3rem; }
.moh-order svg { display: block; width: 16px; height: 16px; fill: none; stroke: currentColor; stroke-width: 1.7; stroke-linecap: round; stroke-linejoin: round; }
.moh-order button { min-height: 32px; width: 32px; padding: 0; display: grid; place-items: center; color: var(--text); background: var(--fill); }
.moh-order button:hover { background: var(--fill-hover); }
.moh-grip { padding: .6rem .35rem; color: var(--muted); cursor: grab; touch-action: none; user-select: none; -webkit-user-select: none; }
.moh-grip svg { stroke-width: 2.6; }
tr:first-child [data-move="up"], tr:first-child [data-move="top"], tr:last-child [data-move="down"] { opacity: .35; }
tr.dragging, tr.dragging:hover { background: var(--accent-soft); }
tr.dragging .moh-grip { cursor: grabbing; }
#moh-playlist .check-field { margin: 1.1rem 0; }
#moh-unsaved { color: var(--warn); font-weight: 600; }
.moh-table audio { display: block; width: 230px; height: 36px; }
.moh-table + .form-actions { margin-top: 2.2rem; }

/* Small parts */
code { padding: .12rem .4rem; font-size: .87em; background: var(--fill); border-radius: 6px; }
.badge {
  display: inline-flex;
  align-items: center;
  gap: .4rem;
  padding: .2rem .65rem;
  border-radius: 999px;
  font-size: .8rem;
  font-weight: 600;
  white-space: nowrap;
}
.badge::before { content: ""; width: 7px; height: 7px; border-radius: 50%; background: currentColor; }
.badge-online { color: var(--ok); background: var(--ok-soft); }
.badge-online::before { background: var(--ok-dot); }
.badge-offline { color: var(--muted); background: var(--fill); }
.badge-error { color: var(--error); background: var(--error-soft); }
.badge-warn { color: var(--warn); background: var(--warn-soft); }
.online { color: var(--ok); }
.offline { color: var(--muted); }
.filter-bar { display: flex; flex-wrap: wrap; gap: .75rem; align-items: center; color: var(--muted); font-size: .9rem; }
.filter-bar a { font-weight: 550; }
.filter-bar strong { color: var(--text); }
.empty-state { margin: 0; color: var(--muted); }
.status-meta { margin: 0; color: var(--muted); font-size: .9rem; }
#status-live { display: flex; flex-direction: column; gap: 1.5rem; }

@media (max-width: 640px) {
  /* One line that scrolls, with the current tab where it can be seen. */
  .topbar-nav { flex-wrap: nowrap; }
  .topbar-nav a[aria-current] { order: -1; }
  .topbar-inner, .page { padding-left: max(1rem, env(safe-area-inset-left)); padding-right: max(1rem, env(safe-area-inset-right)); }
  .page { gap: 1.1rem; padding-top: 1.6rem; }
  .panel-head { padding: 1.1rem 1.1rem 0; }
  .panel-body { padding: 1rem 1.1rem 1.1rem; }
  .table-wrap { margin: 0 -1.1rem; }
  .table-wrap:last-child { margin-bottom: -1.1rem; }
  th:first-child, td:first-child { padding-left: 1.1rem; }
  td { white-space: nowrap; }
  .subform-row td { white-space: normal; }
  .stat-grid { grid-template-columns: 1fr 1fr; gap: .7rem; }
  .stat-card { padding: .9rem 1rem; }
  .form-stack { grid-template-columns: 1fr; }
  /* 16px keeps phones from zooming in on a focused field. */
  input, select, textarea, .inline-form-row input, .inline-form-row select { font-size: 16px; }
}
`

const loginCSS = baseCSS + `
body { display: flex; align-items: center; justify-content: center; padding: 1.5rem; }
.card {
  width: min(400px, 100%);
  padding: 2.5rem 2.25rem 2rem;
  background: var(--surface);
  border: 1px solid var(--line);
  border-radius: 28px;
  box-shadow: 0 30px 70px -30px rgba(16, 24, 40, .35);
}
.login-brand { text-align: center; margin-bottom: 1.8rem; }
.login-brand img { width: 60px; height: 60px; }
.login-brand h1 { margin: .9rem 0 .35rem; font-size: 1.7rem; font-weight: 700; letter-spacing: -.035em; line-height: 1.15; }
.login-brand .sub { margin: 0; color: var(--muted); font-size: .93rem; text-wrap: balance; }
.card label { display: block; margin-bottom: .4rem; font-size: .85rem; font-weight: 550; }
.card input { min-height: 46px; margin-bottom: 1.1rem; font-size: 1rem; }
.card button { width: 100%; min-height: 46px; margin-top: .4rem; font-size: 1rem; }
.hint { margin: 1.3rem 0 0; color: var(--muted); font-size: .84rem; text-align: center; }
`
