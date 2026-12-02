package api

import "github.com/Valden92/routebox/internal/singbox"

// One secret for the daemon session, including candidate validation and rollback.
// Rule publication must never create a new credential or replace the transport.
func (s *Server) clashController() (*singbox.ClashController, error) {
	s.clashOnce.Do(func() {
		s.clash, s.clashErr = singbox.NewClashController(singbox.ClashAPIAddr, nil)
	})
	return s.clash, s.clashErr
}
