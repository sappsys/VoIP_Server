package config

import (
	"fmt"
	"strings"

	"github.com/sappsys/VoIP_Server/internal/router"
)

// FeaturesConfig holds configurable star-code strings from config.toml.
type FeaturesConfig struct {
	Redial        string `toml:"redial"`
	CallReturn    string `toml:"call_return"`
	Transfer      string `toml:"transfer"`
	Park          string `toml:"park"`
	ParkRetrieve  string `toml:"park_retrieve"`
	DNDActivate   string `toml:"dnd_activate"`
	DNDDeactivate string `toml:"dnd_deactivate"`
	// Voicemail opens your mailbox; followed by an extension or a hunt group, that mailbox.
	Voicemail string `toml:"voicemail"`
	// VoicemailLeave followed by an extension: leave a message without ringing it.
	VoicemailLeave string `toml:"voicemail_leave"`
	// ForwardAlways followed by a number: forward every call; alone: stop.
	ForwardAlways string `toml:"forward_always"`
	// ForwardCancel stop all forwarding.
	ForwardCancel string `toml:"forward_cancel"`
	// ForwardBusy followed by a number: forward while busy; alone: stop.
	ForwardBusy string `toml:"forward_busy"`
	// ForwardNoAnswer followed by a number: forward if not answered; alone: stop.
	ForwardNoAnswer string `toml:"forward_no_answer"`
	// ForwardOffline followed by a number: forward while the phone is offline; alone: stop.
	ForwardOffline string `toml:"forward_offline"`
	// Record keyed during a call: start or stop recording it.
	Record string `toml:"record"`
	// TransferOnHangup completes a transfer when the holder of a call hangs up after
	// dialling another number (default true).
	TransferOnHangup *bool `toml:"transfer_on_hangup"`
}

// HangupTransfer reports whether hanging up transfers a held call.
func (f FeaturesConfig) HangupTransfer() bool {
	return f.TransferOnHangup == nil || *f.TransferOnHangup
}

func normalizeStarCode(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return ""
	}
	if !strings.HasPrefix(s, "*") {
		return "*" + s
	}
	return s
}

func setFeatureDefaults(f *FeaturesConfig) {
	def := router.DefaultFeatureCodes()
	if f.Redial == "" {
		f.Redial = def.Redial
	}
	if f.CallReturn == "" {
		f.CallReturn = def.CallReturn
	}
	if f.Transfer == "" {
		f.Transfer = def.Transfer
	}
	if f.Park == "" {
		f.Park = def.Park
	}
	if f.ParkRetrieve == "" {
		f.ParkRetrieve = def.ParkRetrieve
	}
	if f.DNDActivate == "" {
		f.DNDActivate = def.DNDActivate
	}
	if f.DNDDeactivate == "" {
		f.DNDDeactivate = def.DNDDeactivate
	}
	f.setNewCodes(def)
	f.Redial = normalizeStarCode(f.Redial)
	f.CallReturn = normalizeStarCode(f.CallReturn)
	f.Transfer = normalizeStarCode(f.Transfer)
	f.Park = normalizeStarCode(f.Park)
	f.ParkRetrieve = normalizeStarCode(f.ParkRetrieve)
	f.DNDActivate = normalizeStarCode(f.DNDActivate)
	f.DNDDeactivate = normalizeStarCode(f.DNDDeactivate)
}

// FeatureCodes returns router feature codes from config.
func (f FeaturesConfig) FeatureCodes() router.FeatureCodes {
	return router.FeatureCodes{
		Redial:          f.Redial,
		CallReturn:      f.CallReturn,
		Transfer:        f.Transfer,
		Park:            f.Park,
		ParkRetrieve:    f.ParkRetrieve,
		DNDActivate:     f.DNDActivate,
		DNDDeactivate:   f.DNDDeactivate,
		Voicemail:       f.Voicemail,
		VoicemailLeave:  f.VoicemailLeave,
		ForwardAlways:   f.ForwardAlways,
		ForwardCancel:   f.ForwardCancel,
		ForwardBusy:     f.ForwardBusy,
		ForwardNoAnswer: f.ForwardNoAnswer,
		ForwardOffline:  f.ForwardOffline,
		Record:          f.Record,
	}
}

// newCodes are the codes added after the first releases, with their names.
func (f *FeaturesConfig) newCodes(def router.FeatureCodes) []struct {
	name, def string
	code      *string
} {
	return []struct {
		name, def string
		code      *string
	}{
		{"voicemail", def.Voicemail, &f.Voicemail},
		{"voicemail_leave", def.VoicemailLeave, &f.VoicemailLeave},
		{"forward_always", def.ForwardAlways, &f.ForwardAlways},
		{"forward_cancel", def.ForwardCancel, &f.ForwardCancel},
		{"forward_busy", def.ForwardBusy, &f.ForwardBusy},
		{"forward_no_answer", def.ForwardNoAnswer, &f.ForwardNoAnswer},
		{"forward_offline", def.ForwardOffline, &f.ForwardOffline},
		{"record", def.Record, &f.Record},
	}
}

// setNewCodes fills in the newer codes. A default that an older configuration uses
// for something else is left out instead of stopping the PBX from starting.
func (f *FeaturesConfig) setNewCodes(def router.FeatureCodes) {
	used := map[string]bool{}
	for _, c := range []string{f.Redial, f.CallReturn, f.Transfer, f.Park, f.ParkRetrieve, f.DNDActivate, f.DNDDeactivate} {
		used[normalizeStarCode(c)] = true
	}
	codes := f.newCodes(def)
	for _, c := range codes {
		if *c.code = normalizeStarCode(*c.code); *c.code != "" {
			used[*c.code] = true
		}
	}
	for _, c := range codes {
		if *c.code == "" && !used[c.def] {
			*c.code = c.def
		}
	}
}

func (c *Config) validateFeatures() error {
	setFeatureDefaults(&c.Features)
	codes := []struct {
		name, code string
	}{
		{"redial", c.Features.Redial},
		{"call_return", c.Features.CallReturn},
		{"transfer", c.Features.Transfer},
		{"park", c.Features.Park},
		{"park_retrieve", c.Features.ParkRetrieve},
		{"dnd_activate", c.Features.DNDActivate},
		{"dnd_deactivate", c.Features.DNDDeactivate},
	}
	for _, c := range c.Features.newCodes(router.DefaultFeatureCodes()) {
		if *c.code != "" {
			codes = append(codes, struct{ name, code string }{c.name, *c.code})
		}
	}
	seen := map[string]string{}
	for _, item := range codes {
		if !strings.HasPrefix(item.code, "*") {
			return fmt.Errorf("features.%s: must start with *", item.name)
		}
		if prev, ok := seen[item.code]; ok {
			return fmt.Errorf("features: duplicate code %q (%s and %s)", item.code, prev, item.name)
		}
		seen[item.code] = item.name
	}
	if len(c.Features.ParkRetrieve) < 2 {
		return fmt.Errorf("features.park_retrieve: invalid code")
	}
	return nil
}
