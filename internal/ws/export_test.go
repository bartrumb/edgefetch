package ws

// SetReadLimit overrides the maximum incoming WebSocket message size in bytes.
func (c *Conn) SetReadLimit(limit int64) {
	c.conn.SetReadLimit(limit)
}
