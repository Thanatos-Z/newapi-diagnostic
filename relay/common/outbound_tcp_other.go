//go:build !linux

package common

import "net"

func outboundTCPMetrics(net.Conn) (uint32, uint32, bool) {
	return 0, 0, false
}
