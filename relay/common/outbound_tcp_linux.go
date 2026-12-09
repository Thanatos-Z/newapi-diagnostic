package common

import (
	"crypto/tls"
	"net"

	"golang.org/x/sys/unix"
)

func outboundTCPMetrics(conn net.Conn) (uint32, uint32, bool) {
	for {
		tlsConn, ok := conn.(*tls.Conn)
		if !ok {
			break
		}
		conn = tlsConn.NetConn()
	}
	tcp, ok := conn.(*net.TCPConn)
	if !ok {
		return 0, 0, false
	}
	raw, err := tcp.SyscallConn()
	if err != nil {
		return 0, 0, false
	}
	var info *unix.TCPInfo
	var readErr error
	err = raw.Control(func(fd uintptr) {
		info, readErr = unix.GetsockoptTCPInfo(int(fd), unix.IPPROTO_TCP, unix.TCP_INFO)
	})
	if err != nil || readErr != nil || info == nil {
		return 0, 0, false
	}
	return info.Rtt, info.Total_retrans, true
}
