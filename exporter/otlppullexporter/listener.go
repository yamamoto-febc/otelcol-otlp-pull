package otlppullexporter

import (
	"net"
	"sync"
)

// grpc.Stop closes the listener before waiting for handshakes. A connection
// still negotiating HTTP/2 or TLS is not yet a gRPC transport.
type listener struct {
	net.Listener
	mu    sync.Mutex
	conns map[*connection]struct{}
}

type connection struct {
	net.Conn
	listener  *listener
	closeConn func() error
}

func trackConnections(l net.Listener) *listener {
	return &listener{Listener: l, conns: make(map[*connection]struct{})}
}

func (l *listener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	c := &connection{Conn: conn, listener: l, closeConn: sync.OnceValue(conn.Close)}
	l.mu.Lock()
	if l.conns == nil {
		l.mu.Unlock()
		_ = conn.Close()
		return nil, net.ErrClosed
	}
	l.conns[c] = struct{}{}
	l.mu.Unlock()
	return c, nil
}

func (c *connection) Close() error {
	err := c.closeConn()
	c.listener.mu.Lock()
	delete(c.listener.conns, c)
	c.listener.mu.Unlock()
	return err
}

func (l *listener) Close() error {
	err := l.Listener.Close()
	l.mu.Lock()
	conns := l.conns
	l.conns = nil
	l.mu.Unlock()
	for c := range conns {
		_ = c.closeConn()
	}
	return err
}
