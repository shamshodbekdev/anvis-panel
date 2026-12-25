//go:build !linux

package ispmgr

import "net"

// peerUID: only Linux says who a unix socket's peer is; elsewhere no peer is the proxy.
func peerUID(net.Conn) (int, bool) { return 0, false }
