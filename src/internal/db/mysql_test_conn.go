package db

import (
	"context"
	"errors"
	"net"
)

// Only connection tests use this connector. Bound all incoming traffic,
// including TLS and authentication, before the driver joins split packets.
func dialMySQLTest(ctx context.Context, network, addr string) (net.Conn, error) {
	dialer := net.Dialer{Timeout: connectTimeout}
	conn, err := dialer.DialContext(ctx, network, addr)
	if err != nil {
		return nil, err
	}
	return &mysqlTestConn{Conn: conn, remaining: 4 << 20}, nil
}

type mysqlTestConn struct {
	net.Conn
	remaining int
}

func (conn *mysqlTestConn) Read(buf []byte) (int, error) {
	if conn.remaining == 0 {
		return 0, errors.New("MySQL connection test exceeded the 4 MiB response limit")
	}
	n, err := conn.Conn.Read(buf[:min(len(buf), conn.remaining)])
	conn.remaining -= n
	return n, err
}
