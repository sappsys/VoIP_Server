package web

import (
	"errors"
	"fmt"
	"html"
	"net/http"
	"strings"

	"github.com/sappsys/VoIP_Server/internal/config"
	"github.com/sappsys/VoIP_Server/internal/dialrules"
)

// forwardText describes where an extension forwards its calls.
func forwardText(e *config.Extension) string {
	var out []string
	for _, f := range []struct{ when, number string }{
		{"always", e.ForwardAlways}, {"busy", e.ForwardBusy}, {"no answer", e.ForwardNoAnswer}, {"offline", e.ForwardOffline},
	} {
		if f.number != "" {
			out = append(out, f.when+" → "+f.number)
		}
	}
	return strings.Join(out, ", ")
}

// extensionServiceFields are the fields of the extension form for voicemail,
// forwarding, outside calls and recording.
func (s *Server) extensionServiceFields(e *config.Extension) string {
	if e == nil {
		e = &config.Extension{}
	}
	numbers := s.destinations()
	ring := ""
	if e.RingSeconds > 0 {
		ring = fmt.Sprint(e.RingSeconds)
	}
	return formHeading("Voicemail", "Takes calls that are not answered or forwarded.") +
		checkbox("Voicemail", "voicemail", e.Voicemail) +
		voicemailPINFields("PIN for access from other phones", "none: only the own phone opens the mailbox", e.VoicemailPIN != "") +
		formHeading("Call forwarding", "To an extension, a group, or a number outside with the trunk's prefix, e.g. 90 and then the mobile number.") +
		numbers.field("Always", "forward_always", e.ForwardAlways, "Off", e.Extension) +
		numbers.field("When busy", "forward_busy", e.ForwardBusy, "Off", e.Extension) +
		numbers.field("No answer", "forward_no_answer", e.ForwardNoAnswer, "Off", e.Extension) +
		numbers.field("Phone offline", "forward_offline", e.ForwardOffline, "Off", e.Extension) +
		field("Ring for (seconds, empty = default)", fmt.Sprintf(`<input name="ring_seconds" inputmode="numeric" placeholder="default"%s>`, valAttr(ring))) +
		formHeading("Calls to outside numbers", "Emergency numbers can always be called.") +
		selectField("Allowed", "outside_calls", e.OutsideCalls, [2]string{dialrules.All, "All numbers"}, [2]string{dialrules.None, "None"},
			[2]string{dialrules.Only, "Only numbers that start with"}, [2]string{dialrules.Except, "All except numbers that start with"}) +
		field("Numbers", fmt.Sprintf(`<input name="outside_numbers" placeholder="01, 02, 07 (without the trunk's prefix)"%s>`, valAttr(strings.Join(e.OutsideNumbers, ", ")))) +
		formHeading("Recording", "") +
		selectField("Record calls", "record_calls", e.RecordCalls, [2]string{"", "Only on request during a call"}, [2]string{"outside", "All calls with outside numbers"}, [2]string{"all", "All calls"})
}

// voicemailPIN reads the PIN fields of a form. The PIN itself is never shown.
func voicemailPIN(r *http.Request, old string) (string, error) {
	pin := strings.TrimSpace(r.FormValue("voicemail_pin"))
	switch {
	case pin == "" && r.FormValue("voicemail_pin_remove") == "1":
		return "", nil
	case pin == "":
		return old, nil
	case len(pin) < 4 || len(pin) > 15 || strings.Trim(pin, "0123456789") != "":
		return "", errors.New("the voicemail PIN needs 4 to 15 digits")
	}
	return pin, nil
}

func voicemailPINFields(label, none string, set bool) string {
	if set {
		none = "Leave blank to keep current PIN"
	}
	return field(label, fmt.Sprintf(`<input name="voicemail_pin" inputmode="numeric" autocomplete="off" placeholder="%s">`, html.EscapeString(none))) +
		adminOnly(set, checkbox("Remove the PIN", "voicemail_pin_remove", false))
}

// extensionServices reads the fields of extensionServiceFields. Without them, as when a
// script posts only the older fields, nothing changes.
func (s *Server) extensionServices(r *http.Request, e, old *config.Extension) error {
	if _, ok := r.Form["outside_calls"]; !ok {
		return nil
	}
	if old == nil {
		old = &config.Extension{}
	}
	e.Voicemail = r.FormValue("voicemail") == "1"
	pin, err := voicemailPIN(r, e.VoicemailPIN)
	if err != nil {
		return err
	}
	e.VoicemailPIN = pin
	e.OutsideCalls, e.RecordCalls = r.FormValue("outside_calls"), r.FormValue("record_calls")
	e.OutsideNumbers = splitCSV(r.FormValue("outside_numbers"))
	switch e.OutsideCalls {
	case dialrules.All, dialrules.None:
	case dialrules.Only, dialrules.Except:
		if len(e.OutsideNumbers) == 0 {
			return errors.New("enter how the outside numbers start")
		}
	default:
		return errors.New("choose which outside numbers may be called")
	}
	for _, n := range e.OutsideNumbers {
		if strings.Trim(n, "+0123456789 ") != "" {
			return fmt.Errorf("%q is not the start of a telephone number", n)
		}
	}
	if e.RecordCalls != "" && e.RecordCalls != "outside" && e.RecordCalls != "all" {
		return errors.New("choose which calls to record")
	}
	if e.RingSeconds, err = numberField(r, "ring_seconds", "Ring for", 5, 300, 0); err != nil {
		return err
	}
	limits := func(prev string) string { // new limits apply to forwards set before, too
		if e.OutsideCalls != old.OutsideCalls || strings.Join(e.OutsideNumbers, ",") != strings.Join(old.OutsideNumbers, ",") {
			return ""
		}
		return prev
	}
	own := s.config().Features.FeatureCodes().VoicemailLeave + e.Extension
	for _, f := range []struct {
		name, what string
		dest       *string
	}{
		{"forward_always", "Forward always", &e.ForwardAlways}, {"forward_busy", "Forward when busy", &e.ForwardBusy},
		{"forward_no_answer", "Forward on no answer", &e.ForwardNoAnswer}, {"forward_offline", "Forward when offline", &e.ForwardOffline},
	} {
		if n, _ := chosen(r, f.name); e.Voicemail && n == own {
			*f.dest = own // switched on by this very form
			continue
		}
		if *f.dest, err = s.destination(r, f.name, f.what, limits(*f.dest), e); err != nil {
			return err
		}
	}
	return nil
}
