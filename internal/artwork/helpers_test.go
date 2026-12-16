package artwork

import (
	"net"
	"sync"
)

func mustIP(s string) net.IP { return net.ParseIP(s) }

type sync32 struct {
	mu sync.Mutex
	m  map[string]int
}

func (s *sync32) add(k string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.m == nil {
		s.m = map[string]int{}
	}
	s.m[k]++
}

func (s *sync32) count(k string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.m[k]
}
