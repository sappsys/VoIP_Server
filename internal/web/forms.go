package web

import (
	"fmt"
	"html"
	"net/http"
	"strings"

	"github.com/sappsys/VoIP_Server/internal/paging"
	"github.com/sappsys/VoIP_Server/internal/store"
)

const editFormAnchor = "edit-form"

func editLink(path string) string {
	return fmt.Sprintf(`<a class="btn-secondary btn-sm" href="%s#%s">Edit</a>`,
		html.EscapeString(path), editFormAnchor)
}

func rowActions(editLinkHTML, deleteHTML string) string {
	if editLinkHTML == "" && deleteHTML == "" {
		return ""
	}
	if editLinkHTML != "" && deleteHTML != "" {
		return `<div class="row-actions">` + editLinkHTML + deleteHTML + `</div>`
	}
	return editLinkHTML + deleteHTML
}

func hiddenField(name, value string) string {
	return fmt.Sprintf(`<input type="hidden" name="%s" value="%s">`,
		html.EscapeString(name), html.EscapeString(value))
}

func valAttr(v string) string {
	if v == "" {
		return ""
	}
	return ` value="` + html.EscapeString(v) + `"`
}

func checkedAttr(on bool) string {
	if on {
		return " checked"
	}
	return ""
}

func selectedAttr(on bool) string {
	if on {
		return " selected"
	}
	return ""
}

func queryEditID(r *http.Request) int64 {
	var id int64
	fmt.Sscan(r.URL.Query().Get("edit"), &id)
	return id
}

func formID(r *http.Request) int64 {
	var id int64
	fmt.Sscan(r.FormValue("id"), &id)
	return id
}

func editPanelTitle(editing bool, addTitle, editTitle string) string {
	if editing {
		return editTitle
	}
	return addTitle
}

func editSubmitLabel(editing bool, what string) string {
	if editing {
		return "Save changes"
	}
	return "Add " + what
}

func modeSelect(current string) string {
	if current == "" {
		current = "unicast"
	}
	return fmt.Sprintf(`<select name="mode"><option value="unicast"%s>unicast</option><option value="multicast"%s>multicast</option></select>`,
		selectedAttr(current == "unicast"), selectedAttr(current == "multicast"))
}

func pageCodecSelect(current string) string {
	return fmt.Sprintf(`<select name="codec"><option value="pcmu"%s>G.711 µ-law (PCMU)</option><option value="g722"%s>G.722</option></select>`,
		selectedAttr(current != store.PageCodecG722), selectedAttr(current == store.PageCodecG722))
}

// pagePhonesSelect and pageChannelSelect work together: pagingScript offers only the
// channels that the chosen phones have, and shows the note about them.
func pagePhonesSelect(current string) string {
	var b strings.Builder
	b.WriteString(`<select name="phones" id="page-phones">`)
	for _, f := range paging.Formats {
		fmt.Fprintf(&b, `<option value="%s" data-first="%d" data-last="%d" data-note="%s"%s>%s</option>`,
			f.Key, f.First, f.Last, html.EscapeString(f.Note), selectedAttr(f.Key == current), html.EscapeString(f.Name))
	}
	b.WriteString(`</select>`)
	return b.String()
}

func pageChannelSelect(current int) string {
	last := 0
	for _, f := range paging.Formats {
		last = max(last, f.Last)
	}
	var b strings.Builder
	b.WriteString(`<select name="channel" id="page-channel">`)
	for n := 0; n <= last; n++ {
		fmt.Fprintf(&b, `<option value="%d"%s>%d</option>`, n, selectedAttr(n == current), n)
	}
	b.WriteString(`</select>`)
	return b.String()
}

const pagingScript = `<script>
document.addEventListener("DOMContentLoaded", function () {
  var phones = document.getElementById("page-phones"), channel = document.getElementById("page-channel");
  if (!phones) { return; }
  var all = Array.from(channel.options);
  function update() {
    var o = phones.selectedOptions[0], first = Number(o.dataset.first), last = Number(o.dataset.last), was = Number(channel.value);
    channel.replaceChildren.apply(channel, all.filter(function (c) { return c.value >= first && c.value <= last; }));
    channel.value = String(was >= first && was <= last ? was : first);
    document.getElementById("page-note").textContent = o.dataset.note;
  }
  phones.addEventListener("change", update);
  update();
});
</script>`

// multicastText describes where a group's multicast pages go.
func multicastText(p store.PagingGroup) string {
	if p.Mode != "multicast" {
		return p.MulticastAddress
	}
	f := paging.FormatOf(&p)
	text := p.MulticastAddress + " · " + f.Name
	if f.Last > 0 {
		text += fmt.Sprintf(" channel %d", p.Channel)
	}
	return text + " · " + strings.ToUpper(p.Codec)
}

func strategySelect(current string) string {
	if current == "" {
		current = "simultaneous"
	}
	return fmt.Sprintf(`<select name="strategy"><option value="simultaneous"%s>simultaneous</option><option value="sequential"%s>sequential</option></select>`,
		selectedAttr(current == "simultaneous"), selectedAttr(current == "sequential"))
}

func editFormActions(editing bool, listPath, submitButton string) string {
	if editing {
		return formActions(submitButton + cancelEditLink(listPath))
	}
	return formActions(submitButton)
}

func cancelEditLink(path string) string {
	return fmt.Sprintf(` <a class="btn-secondary" href="%s#%s">Cancel</a>`,
		html.EscapeString(path), editFormAnchor)
}

func editPanel(title, inner string) string {
	var b strings.Builder
	b.WriteString(`<section class="panel" id="`)
	b.WriteString(editFormAnchor)
	b.WriteString(`">`)
	if title != "" {
		b.WriteString(`<div class="panel-head"><h2>`)
		b.WriteString(html.EscapeString(title))
		b.WriteString(`</h2></div>`)
	}
	b.WriteString(`<div class="panel-body">`)
	b.WriteString(inner)
	b.WriteString(`</div></section>`)
	return b.String()
}
