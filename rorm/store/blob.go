package store

// GetField reads a cached field value. Returns false if the player
// is not loaded or the field does not exist.
func (s *Store) GetField(playerID, field string) (string, bool) {
	raw, ok := s.players.Load(playerID)
	if !ok {
		return "", false
	}
	entry := raw.(*playerEntry)
	entry.mu.Lock()
	val, exists := entry.fields[field]
	entry.mu.Unlock()
	return val, exists
}

// SetField updates a blob field in cache and marks it dirty for later flush.
func (s *Store) SetField(playerID, field, value string) {
	raw, ok := s.players.Load(playerID)
	if !ok {
		return
	}
	entry := raw.(*playerEntry)
	entry.mu.Lock()
	entry.fields[field] = value
	entry.dirty[field] = true
	entry.mu.Unlock()
}
