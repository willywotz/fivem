package main

import (
	"sync"

	"github.com/gorilla/websocket"
)

// wsConn makes concurrent writes safe: gorilla allows only one writer at a time.
type wsConn struct {
	*websocket.Conn
	id string
	mu sync.Mutex
}

func (c *wsConn) WriteMessage(mt int, data []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Conn.WriteMessage(mt, data)
}

func (c *wsConn) WriteJSON(v any) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.Conn.WriteJSON(v)
}
