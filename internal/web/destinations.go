package web

import (
	"cmp"
	"errors"
	"fmt"
	"html"
	"net/http"
	"slices"
	"strconv"
	"strings"

	"github.com/sappsys/VoIP_Server/internal/config"
)

// destinations are the numbers of the PBX that calls can be sent to, by kind.
type destinations []destination

// owner is, for a mailbox, the extension or group whose it is.
type destination struct{ kind, number, name, owner string }

// destKind is a kind of destination: the first dropdown of a choice offers the kinds,
// the second the configured ones of that kind.
type destKind struct{ key, label string }

// destKinds in the order they are offered. Their keys are not numbers, so that a
// number posted directly still reads as itself.
var destKinds = []destKind{
	{"ext", "Extension"}, {"group", "Hunt group"}, {"menu", "Menu"},
	{"conf", "Conference"}, {"vm", "Voicemail"},
}

// otherNumber is the choice that shows a box for a number that is not in the list.
const otherNumber = "other"

func (s *Server) destinations() destinations {
	var d destinations
	add := func(kind, number, name string) { d = append(d, destination{kind: kind, number: number, name: name}) }
	exts, _ := s.loadExtensions()
	numbers := sortedExtensions(exts)
	for _, n := range numbers {
		add("ext", n, exts[n].DisplayName)
	}
	groups, _ := s.store.ListHuntGroups()
	for _, g := range groups {
		add("group", g.Number, g.Name)
	}
	menus, _ := s.store.ListAttendants()
	for _, m := range menus {
		add("menu", m.Number, m.Name)
	}
	rooms, _ := s.store.ListConferences()
	for _, c := range rooms {
		add("conf", c.Number, c.Name)
	}
	if code := s.config().Features.FeatureCodes().VoicemailLeave; code != "" {
		for _, n := range numbers {
			if exts[n].Voicemail {
				d = append(d, destination{"vm", code + n, exts[n].DisplayName, n})
			}
		}
		for _, g := range groups {
			if g.Voicemail {
				d = append(d, destination{"vm", code + g.Number, "group " + cmp.Or(g.Name, g.Number), g.Number})
			}
		}
	}
	return d
}

func (d destinations) field(label, name, current, def, self string, extras ...[2]string) string {
	return field(label, d.choose(name, current, def, self, extras...))
}

// label is how a number is shown: with the name of what it calls, if known.
func (d destinations) label(number string) string {
	for _, o := range d {
		if o.number != number {
			continue
		}
		if o.kind == "vm" {
			return "voicemail of " + o.itemLabel()
		}
		return o.itemLabel()
	}
	return number
}

// itemLabel is how a destination is offered in the dropdown of its kind. A mailbox
// goes by its owner: its own number is the voicemail code in front of that.
func (o destination) itemLabel() string {
	number := cmp.Or(o.owner, o.number)
	if o.name != "" && o.name != number {
		return number + " – " + o.name
	}
	return number
}

// choose is two dropdowns: what kind of destination, then which one of that kind.
// The first choice, def, is what happens without a number, so that it can always be
// chosen again; extras are further choices that are not numbers. The last kind is any
// other number, typed into a box. The style sheet shows only the second dropdown or
// box of the kind chosen. self, the number the setting belongs to, is not offered.
func (d destinations) choose(name, current, def, self string, extras ...[2]string) string {
	byKind := map[string][]destination{}
	kind := ""
	for _, o := range d {
		if o.number == self && self != "" {
			continue
		}
		byKind[o.kind] = append(byKind[o.kind], o)
		if o.number == current && kind == "" {
			kind = o.kind
		}
	}
	for _, x := range extras {
		if x[0] == current {
			kind = current
		}
	}
	typed := ""
	if current != "" && kind == "" {
		kind, typed = otherNumber, current
	}
	var b strings.Builder
	b.WriteString(`<span class="dest">`)
	fmt.Fprintf(&b, `<select name="%s" class="dest-kind" autocomplete="off"><option value=""%s>%s</option>`, name, selectedAttr(kind == ""), html.EscapeString(def))
	for _, x := range extras {
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(x[0]), selectedAttr(kind == x[0]), html.EscapeString(x[1]))
	}
	for _, k := range destKinds {
		if len(byKind[k.key]) > 0 {
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, k.key, selectedAttr(kind == k.key), k.label)
		}
	}
	fmt.Fprintf(&b, `<option value="%s"%s>Another number…</option></select>`, otherNumber, selectedAttr(kind == otherNumber))
	for _, k := range destKinds {
		if len(byKind[k.key]) == 0 {
			continue
		}
		fmt.Fprintf(&b, `<select name="%s_%s" class="dest-item dest-%s" autocomplete="off" aria-label="%s">`, name, k.key, k.key, k.label)
		for _, o := range byKind[k.key] {
			fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(o.number), selectedAttr(kind == k.key && o.number == current), html.EscapeString(o.itemLabel()))
		}
		b.WriteString(`</select>`)
	}
	fmt.Fprintf(&b, `<input class="dest-other" name="%s_other" autocomplete="off" aria-label="Another number" placeholder="with the trunk's prefix, e.g. 9001632960123"%s>`, name, valAttr(typed))
	b.WriteString(`</span>`)
	return b.String()
}

// chosen reads a field made by choose; empty is the default. A number or an extra
// choice posted directly reads as itself.
func chosen(r *http.Request, name string) (string, error) {
	v := strings.TrimSpace(r.FormValue(name))
	if v == otherNumber {
		if v = strings.TrimSpace(r.FormValue(name + "_other")); v == "" {
			return "", errors.New("enter the other number, or choose one from the list")
		}
		return v, nil
	}
	for _, k := range destKinds {
		if v == k.key {
			n := strings.TrimSpace(r.FormValue(name + "_" + k.key))
			if n == "" {
				return "", fmt.Errorf("choose which %s", strings.ToLower(k.label))
			}
			return n, nil
		}
	}
	return v, nil
}

// extensionOptions offers the extensions, and none. current stays on offer even if it
// was deleted.
func (s *Server) extensionOptions(current string) [][2]string {
	exts, _ := s.loadExtensions()
	options := [][2]string{{"", "None"}}
	for _, n := range sortedExtensions(exts) {
		label := n
		if name := exts[n].DisplayName; name != "" && name != n {
			label += " – " + name
		}
		options = append(options, [2]string{n, label})
	}
	if current != "" && exts[current] == nil {
		options = append(options, [2]string{current, current + " (deleted)"})
	}
	return options
}

func sortedExtensions(exts map[string]*config.Extension) []string {
	var numbers []string
	for n := range exts {
		numbers = append(numbers, n)
	}
	slices.Sort(numbers)
	return numbers
}

// destination reads a destination from a form. Empty is allowed; e is the extension
// that forwards to it, if any. A number that was stored before is not checked again.
func (s *Server) destination(r *http.Request, name, what, old string, e *config.Extension) (string, error) {
	number, err := chosen(r, name)
	if err != nil {
		return "", fmt.Errorf("%s: %w", what, err)
	}
	if number == "" || number == old || s.pbx == nil {
		return number, nil
	}
	if err := s.pbx.CheckDestination(number, e); err != nil {
		return "", fmt.Errorf("%s: %w", what, err)
	}
	return number, nil
}

// usedBy names what sends calls to a number, or is empty.
func (s *Server) usedBy(number string) string {
	routes, _ := s.store.ListTrunkRoutes()
	for _, r := range routes {
		if r.RouteType != "all" && r.RouteTarget == number || r.NoAnswer == number || r.Closed == number {
			return fmt.Sprintf("the inbound rule of trunk %d", r.TrunkID)
		}
	}
	groups, _ := s.store.ListHuntGroups()
	for _, g := range groups {
		if g.NoAnswer == number && g.Number != number {
			return "hunt group " + g.Number
		}
	}
	menus, _ := s.store.ListAttendants()
	for _, m := range menus {
		used := m.TimeoutTarget == number
		for _, target := range m.Keys {
			used = used || target == number
		}
		if used && m.Number != number {
			return "menu " + m.Number
		}
	}
	exts, _ := s.loadExtensions()
	for n, e := range exts {
		if n != number && slices.Contains([]string{e.ForwardAlways, e.ForwardBusy, e.ForwardNoAnswer, e.ForwardOffline}, number) {
			return "the forwarding of extension " + n
		}
	}
	return ""
}

// numberField reads a whole number from lo to hi; blank is def.
func numberField(r *http.Request, name, what string, lo, hi, def int) (int, error) {
	v := strings.TrimSpace(r.FormValue(name))
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil || n < lo || n > hi {
		return 0, fmt.Errorf("%s must be a number from %d to %d", what, lo, hi)
	}
	return n, nil
}

func numberInput(name string, value, lo, hi int) string {
	return fmt.Sprintf(`<input name="%s" type="number" min="%d" max="%d" value="%d" required>`, name, lo, hi, value)
}

func selectField(label, name, current string, options ...[2]string) string {
	var b strings.Builder
	for _, o := range options {
		fmt.Fprintf(&b, `<option value="%s"%s>%s</option>`, html.EscapeString(o[0]), selectedAttr(o[0] == current), html.EscapeString(o[1]))
	}
	return field(label, `<select name="`+name+`">`+b.String()+`</select>`)
}

func checkbox(label, name string, on bool) string {
	return checkField(label, fmt.Sprintf(`<input type="checkbox" name="%s" value="1"%s>`, name, checkedAttr(on)))
}

func formHeading(text, note string) string {
	out := `<h3 class="form-heading">` + html.EscapeString(text)
	if note != "" {
		out += `<span class="cell-detail">` + html.EscapeString(note) + `</span>`
	}
	return out + `</h3>`
}

// actionForm is a form of one button.
func actionForm(action, class, label, confirm string, hidden ...string) string {
	var b strings.Builder
	for i := 0; i+1 < len(hidden); i += 2 {
		b.WriteString(hiddenField(hidden[i], hidden[i+1]))
	}
	ask := ""
	if confirm != "" {
		ask = ` onsubmit="return confirm('` + html.EscapeString(confirm) + `')"`
	}
	return fmt.Sprintf(`<form class="inline-form" method="post" action="%s"%s>%s<button type="submit" class="%s btn-sm">%s</button></form>`,
		html.EscapeString(action), ask, b.String(), class, html.EscapeString(label))
}

// backTo is the page a form was on, if it is one of ours.
func backTo(r *http.Request, fallback string) string {
	if b := r.FormValue("back"); strings.HasPrefix(b, "/") && !strings.HasPrefix(b, "//") && !strings.ContainsAny(b, "\\\r\n") {
		return b
	}
	return fallback
}

var errNoPBX = errors.New("the PBX is not running")
