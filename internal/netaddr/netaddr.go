// Package netaddr decides which network addresses the server may connect to on a person's behalf.
package netaddr

import "net"

// IsPublic reports whether ip is a public unicast address. No loopback, private, link-local, CGNAT, reserved, multicast or
// documentation ranges, and IPv6 forms that embed an IPv4 address are judged by that address.
func IsPublic(ip net.IP) bool {
	if v4 := ip.To4(); v4 != nil {
		return isPublicV4(v4)
	}
	b := ip.To16()
	if b == nil {
		return false
	}
	embedded := true // ::a.b.c.d (IPv4-compatible, also :: and ::1)
	for i := 0; i < 12; i++ {
		if b[i] != 0 {
			embedded = false
			break
		}
	}
	nat64 := b[0] == 0x00 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b // 64:ff9b::/96
	if embedded || nat64 {
		return isPublicV4(b[12:16])
	}
	if b[0] == 0x20 && b[1] == 0x02 { // 2002::/16 (6to4) embeds an IPv4 address
		return isPublicV4(b[2:6])
	}
	if b[0]&0xe0 != 0x20 { // only 2000::/3 is global unicast
		return false
	}
	if b[0] == 0x20 && b[1] == 0x01 && b[2] == 0x0d && b[3] == 0xb8 { // 2001:db8::/32 documentation
		return false
	}
	return true
}

// isPublicV4 reports whether the 4-byte address b is public unicast.
func isPublicV4(b []byte) bool {
	x, y, z := b[0], b[1], b[2]
	//nolint:staticcheck // QF1001: a negated list of the excluded ranges reads better than De Morgan's form
	return !(x == 0 || x == 10 || x == 127 || x >= 224 || // this net, private, loopback, multicast, reserved, broadcast
		(x == 100 && y >= 64 && y <= 127) || // CGNAT
		(x == 169 && y == 254) || // link-local (cloud metadata)
		(x == 172 && y >= 16 && y <= 31) ||
		(x == 192 && y == 168) ||
		(x == 192 && y == 0 && (z == 0 || z == 2)) || // IETF protocol assignments, TEST-NET-1
		(x == 198 && (y == 18 || y == 19)) || // benchmarking
		(x == 198 && y == 51 && z == 100) ||
		(x == 203 && y == 0 && z == 113)) // TEST-NET-2/3
}
