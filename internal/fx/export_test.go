package fx

// InflightWaiters returns the number of callers currently coalesced on an
// in-flight FX lookup for (base, quote, dateISO).
func InflightWaiters(s *Service, base, quote, dateISO string) int {
	key := base + "|" + quote + "|" + dateISO
	s.mu.Lock()
	defer s.mu.Unlock()
	call, ok := s.inflight[key]
	if !ok {
		return 0
	}
	return call.waiters
}
