package tones

import "sync/atomic"

var defaultProfile atomic.Pointer[Profile]

// SetDefaultProfile records the server tone plan for call signalling.
func SetDefaultProfile(p Profile) {
	defaultProfile.Store(&p)
}

// DefaultProfile returns the configured server tone plan.
func DefaultProfile() Profile {
	if p := defaultProfile.Load(); p != nil {
		return *p
	}
	return ukProfile()
}
