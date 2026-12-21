// SPDX-License-Identifier: MPL-2.0

package diago

import (
	"net"

	"github.com/emiago/sipgo/sip"
)

// ContactBehindNAT reports whether a Contact names a private address although the
// message came from somewhere else. Requests within the dialog then have to go to
// the source address; the Contact cannot be reached. A public Contact is left
// alone, because providers answer from one host and take requests on another.
//
// VoIP_Server patch.
func ContactBehindNAT(contact *sip.ContactHeader, source string) bool {
	if contact == nil || source == "" {
		return false
	}
	ip := net.ParseIP(contact.Address.Host)
	host, _, err := net.SplitHostPort(source)
	if err != nil || ip == nil || !(ip.IsPrivate() || ip.IsLinkLocalUnicast()) {
		return false
	}
	src := net.ParseIP(host)
	return src != nil && !src.Equal(ip)
}
