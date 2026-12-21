package config

import "testing"

func TestRTPPortRange(t *testing.T) {
	for _, tc := range []struct {
		start, end int
		ok         bool
	}{
		{0, 0, true}, {10000, 20000, true}, {10000, 10007, true},
		{10000, 10006, false}, {10001, 20000, false}, {20000, 10000, false},
		{10000, 0, false}, {0, 20000, false}, {10000, 70000, false}, {80, 20000, false},
	} {
		err := MediaConfig{RTPPortStart: tc.start, RTPPortEnd: tc.end}.validate()
		if (err == nil) != tc.ok {
			t.Errorf("%d-%d: %v", tc.start, tc.end, err)
		}
	}
}
