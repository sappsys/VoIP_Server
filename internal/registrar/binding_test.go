package registrar

import (
	"testing"
	"time"

	"github.com/emiago/sipgo/sip"
	"github.com/icholy/digest"
	"github.com/sappsys/VoIP_Server/internal/config"
)

func testBinding(host, source string, missed int) Binding {
	return Binding{
		Contact: sip.ContactHeader{Address: sip.Uri{User: "101", Host: host, Port: 5060}},
		Expires: time.Now().Add(time.Hour),
		source:  source,
		missed:  missed,
	}
}

func testRegistrar(bindings ...Binding) *Registrar {
	r := New("lab.local", config.ServerConfig{}, map[string]*config.Extension{
		"101": {Extension: "101", Password: "secret", Enabled: true},
		"102": {Extension: "102", Password: "secret"},
	}, nil)
	r.bindings["101"] = bindings
	return r
}

func TestDialTargetPrefersNewestReachable(t *testing.T) {
	expired := testBinding("10.0.0.9", "", 0)
	expired.Expires = time.Now().Add(-time.Second)
	for _, tc := range []struct {
		name     string
		bindings []Binding
		want     string
	}{
		{"newest", []Binding{testBinding("10.0.0.1", "", 0), testBinding("10.0.0.2", "", 0)}, "10.0.0.2"},
		{"newest is dead", []Binding{testBinding("10.0.0.1", "", 0), testBinding("10.0.0.2", "", 3)}, "10.0.0.1"},
		{"all dead", []Binding{testBinding("10.0.0.1", "", 3), testBinding("10.0.0.2", "", 3)}, "10.0.0.2"},
		{"expired", []Binding{testBinding("10.0.0.1", "", 3), expired}, "10.0.0.1"},
		{"none", []Binding{expired}, ""},
	} {
		uri, _, _, ok := testRegistrar(tc.bindings...).DialTarget("101")
		if uri.Host != tc.want || ok != (tc.want != "") {
			t.Errorf("%s: %q %v, want %q", tc.name, uri.Host, ok, tc.want)
		}
	}
}

func TestTrustedComparesAddress(t *testing.T) {
	// Behind NAT: the contact is private, the REGISTER came from a public address.
	r := testRegistrar(testBinding("192.168.1.5", "203.0.113.7:40000", 0))
	for source, want := range map[string]bool{
		"203.0.113.7:40000": true,
		"203.0.113.7:51234": true, // phones use several ports
		"203.0.113.8:40000": false,
		"192.168.1.5:5060":  false, // only claimed in the contact
		"":                  false,
	} {
		if got := r.Trusted("101", source); got != want {
			t.Errorf("%q: %v, want %v", source, got, want)
		}
	}
	if r.Trusted("102", "203.0.113.7:40000") {
		t.Error("address of another extension accepted")
	}
}

func TestAuthenticateInvite(t *testing.T) {
	r := testRegistrar()
	invite := func() *sip.Request {
		req := sip.NewRequest(sip.INVITE, sip.Uri{User: "900", Host: "lab.local"})
		req.AppendHeader(&sip.FromHeader{Address: sip.Uri{User: "101", Host: "lab.local"}, Params: sip.NewParams()})
		req.AppendHeader(&sip.ToHeader{Address: sip.Uri{User: "900", Host: "lab.local"}})
		return req
	}
	for _, ext := range []string{"102", "999"} {
		if ok, res := r.Authenticate(invite(), ext); ok || res.StatusCode != sip.StatusForbidden {
			t.Errorf("%s: disabled or unknown extension must get 403", ext)
		}
	}
	for password, want := range map[string]bool{"secret": true, "wrong": false} {
		ok, res := r.Authenticate(invite(), "101")
		if ok || res.StatusCode != sip.StatusUnauthorized {
			t.Fatal("no challenge")
		}
		chal, err := digest.ParseChallenge(res.GetHeader("WWW-Authenticate").Value())
		if err != nil {
			t.Fatal(err)
		}
		cred, err := digest.Digest(chal, digest.Options{Method: "INVITE", URI: "sip:900@lab.local", Username: "101", Password: password})
		if err != nil {
			t.Fatal(err)
		}
		req := invite()
		req.AppendHeader(sip.NewHeader("Authorization", cred.String()))
		if ok, _ := r.Authenticate(req, "101"); ok != want {
			t.Errorf("password %q: %v, want %v", password, ok, want)
		}
	}
}
