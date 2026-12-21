package trunk

import (
	"context"
	"testing"
	"time"

	"github.com/sappsys/VoIP_Server/internal/config"
)

func TestForSource(t *testing.T) {
	cfg := &config.Config{Trunks: []config.TrunkConfig{
		{Name: "off", Server: "192.0.2.1", Enabled: false},
		{Name: "a", Server: "192.0.2.1:5080", Enabled: true},
		{Name: "b", Server: "sip.example.test", InboundHosts: []string{"198.51.100.0/24", "203.0.113.9"}, Enabled: true},
	}}
	h := NewHandler(nil, nil, cfg, nil)
	h.addrs = map[string]resolved{"sip.example.test": {[]string{"203.0.113.5"}, time.Now()}}
	for source, want := range map[string]string{
		"192.0.2.1:5060":     "a",
		"203.0.113.5:40000":  "b", // the resolved server
		"203.0.113.9:5060":   "b",
		"198.51.100.77:5060": "b",
		"198.51.101.1:5060":  "",
		"203.0.113.50:5060":  "",
		"nonsense":           "",
	} {
		got := ""
		if tr := h.ForSource(context.Background(), source); tr != nil {
			got = tr.Name
		}
		if got != want {
			t.Errorf("%s: trunk %q, want %q", source, got, want)
		}
	}
}
