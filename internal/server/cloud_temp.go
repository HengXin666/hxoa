package server

import "github.com/HengXin666/hxoa/internal/cloudagent"

// tempCloudTokens makes every token a cloud agent link names a temporary
// connection, once per link, so one the owner later keeps as theirs stays so.
func (s *Server) tempCloudTokens(svc *cloudagent.Service) {
	temp := true
	svc.TempLinks(func(id string) bool {
		t, _ := s.Store.TokenByID(id)
		if t == nil || t.Temp {
			return true
		}
		return s.Store.SetTokenKind(id, &temp, nil) == nil
	})
}
