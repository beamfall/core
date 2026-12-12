//go:build !linux && !darwin && !windows

package remoteaccess

import "net"

func boundTCPUnsentBacklog(conn *net.TCPConn) net.Conn { return conn }
