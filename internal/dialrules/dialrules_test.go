package dialrules

import (
	"testing"

	"github.com/sappsys/VoIP_Server/internal/config"
)

var uk = config.SecurityConfig{CountryCode: "44", EmergencyNumbers: []string{"999", "112"}}

func TestNormalize(t *testing.T) {
	for in, want := range map[string]string{
		"+44 20 7946 0000":    "02079460000",
		"0044(0)20 7946 0000": "02079460000",
		"020-7946-0000":       "02079460000",
		"+1 212 555 0100":     "0012125550100",
		"anonymous":           "",
		"+44":                 "0044",
	} {
		if got := Normalize(in, "44"); got != want {
			t.Errorf("Normalize(%q) = %q, want %q", in, got, want)
		}
	}
	if got := Normalize("+4420", ""); got != "004420" {
		t.Errorf("without a country code: %q", got)
	}
}

func TestAllowed(t *testing.T) {
	only := &config.Extension{OutsideCalls: Only, OutsideNumbers: []string{"01", "02", "07"}}
	except := &config.Extension{OutsideCalls: Except, OutsideNumbers: []string{"09", "00"}}
	none := &config.Extension{OutsideCalls: None}
	for _, tc := range []struct {
		name string
		e    *config.Extension
		n    string
		want bool
	}{
		{"no limits", &config.Extension{}, "09098790000", true},
		{"only: listed", only, "02079460000", true},
		{"only: listed, international form", only, "+442079460000", true},
		{"only: not listed", only, "09098790000", false},
		{"only: abroad", only, "0012125550100", false},
		{"only: emergency", only, "999", true},
		{"only: number hidden", only, "14102079460000", true},
		{"except: other", except, "02079460000", true},
		{"except: listed", except, "09098790000", false},
		{"except: listed, international form", except, "00449098790000", false},
		{"except: listed, plus form", except, "+449098790000", false},
		{"except: listed behind 141", except, "14109098790000", false},
		{"except: listed behind 1470", except, "147009098790000", false},
		{"except: abroad", except, "+12125550100", false},
		{"except: star", except, "*09098790000", false},
		{"none", none, "02079460000", false},
		{"none: emergency", none, "112", true},
		{"none: emergency with more digits", none, "99912", false},
		{"unknown policy is strict", &config.Extension{OutsideCalls: "typo"}, "020", false},
	} {
		if got := Allowed(tc.e, tc.n, uk); got != tc.want {
			t.Errorf("%s: Allowed(%q) = %v", tc.name, tc.n, got)
		}
	}
}

func TestMatchesAndWithheld(t *testing.T) {
	if !Matches("020 7946 0000", "+442079460000", "44") || !Matches("+44 20 7946*", "02079460001", "44") {
		t.Error("blocked number not recognised")
	}
	if Matches("02079460000", "02079460001", "44") || Matches("*", "0207", "44") || Matches("", "", "44") {
		t.Error("blocked the wrong caller")
	}
	if !Withheld("Anonymous") || !Withheld("") || Withheld("02079460000") {
		t.Error("withheld numbers")
	}
}
