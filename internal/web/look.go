package web

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"strings"

	"github.com/sappsys/VoIP_Server/internal/store"
)

// palette is one brightness of a theme. The softer tints are mixed from these.
type palette struct {
	bg, surface, surface2, text, muted string
	accent                             string // links and marks, on bg and surface
	solid, solidHover, onAccent        string // buttons and switches
}

type theme struct {
	key, name, about string
	radius           int // of panels, in px
	light, dark      palette
}

// themes are offered in this order; the first is the default.
var themes = []theme{
	{"azure", "Azure", "Clear blue on cool grey", 20,
		palette{"#f3f4f6", "#ffffff", "#f6f7f9", "#15171c", "#5d626e", "#0b5fe0", "#1267ee", "#0b58d3", "#ffffff"},
		palette{"#0a0b0d", "#16181c", "#1d1f24", "#f3f4f6", "#9ca1ac", "#6fabff", "#2470ec", "#1f66da", "#ffffff"}},
	{"graphite", "Graphite", "Monochrome with crisp corners", 10,
		palette{"#f4f4f4", "#ffffff", "#f7f7f7", "#111111", "#5c5c5c", "#111111", "#1a1a1a", "#3a3a3a", "#ffffff"},
		palette{"#0c0c0c", "#171717", "#1f1f1f", "#f5f5f5", "#a0a0a0", "#ffffff", "#f2f2f2", "#cfcfcf", "#111111"}},
	{"lagoon", "Lagoon", "Teal over deep-sea navy", 20,
		palette{"#eef5f6", "#ffffff", "#f3f8f9", "#0e1f24", "#4f666d", "#08707f", "#0b7a8a", "#086676", "#ffffff"},
		palette{"#06121a", "#0d1e29", "#132836", "#e9f5f8", "#8fabb6", "#4fd3e0", "#36c3d2", "#5ad3df", "#04222a"}},
	{"grove", "Grove", "Leafy green, easy on the eye", 22,
		palette{"#f2f5f0", "#ffffff", "#f5f8f3", "#172018", "#586659", "#1f7040", "#247a47", "#1b663a", "#ffffff"},
		palette{"#0b100c", "#151c16", "#1c251e", "#eef4ee", "#9aaa9c", "#7bd69a", "#57c47e", "#74d295", "#06210f"}},
	{"iris", "Iris", "Violet with a soft lilac haze", 24,
		palette{"#f5f3fb", "#ffffff", "#f8f6fd", "#1b1728", "#645e78", "#6438d6", "#6d42e0", "#5a31c8", "#ffffff"},
		palette{"#0d0a16", "#181426", "#201b32", "#f3f0fc", "#a59dbd", "#b79cff", "#7a50ea", "#6d42dd", "#ffffff"}},
	{"ember", "Ember", "Warm sand and terracotta", 18,
		palette{"#f8f4ef", "#fffdfa", "#faf6f0", "#241a14", "#6f5f54", "#ad4315", "#b84a19", "#9b3b11", "#ffffff"},
		palette{"#120d0a", "#1e1713", "#281f19", "#f8f0ea", "#b3a196", "#ffa376", "#f08a57", "#ffa479", "#2a1003"}},
	{"rose", "Rose", "Raspberry on blush", 26,
		palette{"#faf3f5", "#ffffff", "#fcf6f8", "#26141b", "#745f67", "#bf1f56", "#c9265f", "#ab1b4e", "#ffffff"},
		palette{"#130a0e", "#201318", "#2a1a21", "#fbeff3", "#b89fa8", "#ff8fb1", "#d2336b", "#c12b60", "#ffffff"}},
}

const (
	modeAuto  = "auto"
	modeLight = "light"
	modeDark  = "dark"
)

func validMode(m string) bool { return m == modeAuto || m == modeLight || m == modeDark }

func themeByKey(key string) (theme, bool) {
	for _, t := range themes {
		if t.key == key {
			return t, true
		}
	}
	return themes[0], false
}

// look is how a user wants the pages to appear.
type look struct {
	theme theme
	mode  string
}

// newLook falls back to the defaults for anything unknown.
func newLook(themeKey, mode string) look {
	t, _ := themeByKey(themeKey)
	if !validMode(mode) {
		mode = modeAuto
	}
	return look{t, mode}
}

const lookCookie = "voip_look"

// cookieLook is for the sign-in page, where the user is not known yet.
func cookieLook(r *http.Request) look {
	c, err := r.Cookie(lookCookie)
	if err != nil {
		return newLook("", "")
	}
	t, m, _ := strings.Cut(c.Value, ".")
	return newLook(t, m)
}

func (l look) setCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{Name: lookCookie, Value: l.theme.key + "." + l.mode, Path: "/",
		MaxAge: 365 * 24 * 3600, HttpOnly: true, SameSite: http.SameSiteLaxMode})
}

func (s *Server) userLook(u *store.WebUser) look {
	t, m, err := s.store.WebLook(u.ID)
	if err != nil && s.log != nil {
		s.log.Warn("read web theme", "user", u.Username, "error", err)
	}
	return newLook(t, m)
}

func (s *Server) look(r *http.Request) look {
	if u := s.currentUser(r); u != nil {
		return s.userLook(u)
	}
	return cookieLook(r)
}

func (p palette) vars() string {
	var b strings.Builder
	for _, v := range [][2]string{{"bg", p.bg}, {"surface", p.surface}, {"surface-2", p.surface2}, {"text", p.text},
		{"muted", p.muted}, {"accent", p.accent}, {"accent-solid", p.solid}, {"accent-solid-hover", p.solidHover},
		{"on-accent", p.onAccent}} {
		fmt.Fprintf(&b, "--%s:%s;", v[0], v[1])
	}
	return b.String()
}

const (
	lightVars = `color-scheme:light;--bg-glow:color-mix(in srgb,var(--accent-solid) 8%,transparent);
--fill:color-mix(in srgb,var(--text) 7%,transparent);--fill-hover:color-mix(in srgb,var(--text) 12%,transparent);
--line:color-mix(in srgb,var(--text) 9%,transparent);--line-strong:color-mix(in srgb,var(--text) 17%,transparent);
--accent-soft:color-mix(in srgb,var(--accent-solid) 10%,transparent);--ring:color-mix(in srgb,var(--accent-solid) 30%,transparent);
--bar:color-mix(in srgb,var(--surface) 76%,transparent);--knob:#fff;--switch-off:color-mix(in srgb,var(--text) 24%,var(--surface));
--ok:#13703a;--ok-soft:rgba(28,168,84,.13);--ok-dot:#22b45c;--warn:#8a5300;--warn-soft:rgba(240,160,20,.17);
--error:#c0262d;--error-soft:rgba(224,49,56,.1);
--shadow:0 1px 2px rgba(16,24,40,.04),0 10px 30px -14px rgba(16,24,40,.14);`
	darkVars = `color-scheme:dark;--bg-glow:color-mix(in srgb,var(--accent-solid) 14%,transparent);
--fill:color-mix(in srgb,var(--text) 9%,transparent);--fill-hover:color-mix(in srgb,var(--text) 15%,transparent);
--line:color-mix(in srgb,var(--text) 9%,transparent);--line-strong:color-mix(in srgb,var(--text) 17%,transparent);
--accent-soft:color-mix(in srgb,var(--accent-solid) 20%,transparent);--ring:color-mix(in srgb,var(--accent-solid) 42%,transparent);
--bar:color-mix(in srgb,var(--surface) 74%,transparent);--knob:#fff;--switch-off:color-mix(in srgb,var(--text) 26%,var(--surface));
--ok:#5fdc92;--ok-soft:rgba(52,199,113,.15);--ok-dot:#38d07b;--warn:#ffc562;--warn-soft:rgba(255,180,50,.15);
--error:#ff8a8a;--error-soft:rgba(255,92,92,.15);
--shadow:0 1px 0 rgba(255,255,255,.03) inset,0 14px 34px -18px rgba(0,0,0,.8);`
)

// headHTML sets the colours of a page.
func (l look) headHTML() string {
	t := l.theme
	light := ":root{" + t.light.vars() + lightVars + "}"
	dark := ":root{" + t.dark.vars() + darkVars + "}"
	var css, meta string
	switch l.mode {
	case modeLight:
		css, meta = light, `<meta name="theme-color" content="`+t.light.bg+`">`
	case modeDark:
		css, meta = dark, `<meta name="theme-color" content="`+t.dark.bg+`">`
	default:
		css = light + "\n@media (prefers-color-scheme: dark){" + dark + "}"
		meta = `<meta name="theme-color" media="(prefers-color-scheme: light)" content="` + t.light.bg + `">` +
			`<meta name="theme-color" media="(prefers-color-scheme: dark)" content="` + t.dark.bg + `">`
	}
	return fmt.Sprintf("%s\n<style>\n:root{--radius:%dpx;--radius-sm:%dpx}\n%s\n</style>", meta, t.radius, min(12, t.radius-2), css)
}

func modeOptions(cur string) string {
	return `<option value="auto"` + selectedAttr(cur == modeAuto) + `>Auto</option>` +
		`<option value="light"` + selectedAttr(cur == modeLight) + `>Light</option>` +
		`<option value="dark"` + selectedAttr(cur == modeDark) + `>Dark</option>`
}

// modeForm is the Light/Dark/Auto choice in the top bar. It returns to the page it was
// used on.
func modeForm(cur, page string) string {
	return `<form class="mode-form" method="post" action="/settings/look">` + hiddenField("next", page) +
		`<select name="mode" aria-label="Light or dark" title="Light or dark" onchange="this.form.submit()">` + modeOptions(cur) +
		`</select><noscript><button type="submit">Set</button></noscript></form>`
}

func swatch(p palette) string {
	return fmt.Sprintf(`<span style="background:%s"><i style="background:%s"></i><b style="background:%s"></b></span>`,
		p.bg, p.surface, p.solid)
}

func lookPanel(cur look) string {
	var cards strings.Builder
	for _, t := range themes {
		fmt.Fprintf(&cards, `<label class="theme-card"><input type="radio" name="theme" value="%s"%s><span class="theme-swatch" aria-hidden="true">%s%s</span><span class="theme-name">%s</span><span class="theme-about">%s</span></label>`,
			t.key, checkedAttr(t.key == cur.theme.key), swatch(t.light), swatch(t.dark), html.EscapeString(t.name), html.EscapeString(t.about))
	}
	return panel("Theme", formPost("/settings/look",
		`<fieldset class="theme-grid"><legend>Colours, shown light and dark</legend>`+cards.String()+`</fieldset>`+
			field("Light or dark", `<select name="mode">`+modeOptions(cur.mode)+`</select>`)+
			formActions(`<button type="submit">Apply theme</button><span class="cell-detail">Saved for your own account. Auto follows your device.</span>`)))
}

// localPath reports whether a redirect target is a page of this server.
func localPath(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//") && !strings.ContainsAny(p, "\\\r\n\t")
}

// handleLookSave sets the theme, the mode, or both: what the form does not name stays.
func (s *Server) handleLookSave(w http.ResponseWriter, r *http.Request) {
	if !requirePOST(w, r) {
		return
	}
	u := s.currentUser(r)
	if u == nil {
		redirectTo(w, r, "/login")
		return
	}
	l := s.userLook(u)
	if key := r.FormValue("theme"); key != "" {
		t, ok := themeByKey(key)
		if !ok {
			s.saved(w, r, errors.New("unknown theme"), "")
			return
		}
		l.theme = t
	}
	if m := r.FormValue("mode"); m != "" {
		if !validMode(m) {
			s.saved(w, r, errors.New("the mode must be light, dark or auto"), "")
			return
		}
		l.mode = m
	}
	if err := s.store.SetWebLook(u.ID, l.theme.key, l.mode); err != nil {
		s.saved(w, r, err, "")
		return
	}
	l.setCookie(w)
	next := r.FormValue("next")
	if !localPath(next) {
		next = "/settings"
	}
	redirectTo(w, r, next)
}
