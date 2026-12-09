package web

import (
	"net/http"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
)

// sessionInfo is the answer of login and /api/auth/me.
type sessionInfo struct {
	User      domain.User `json:"user"`
	CSRFToken string      `json:"csrfToken"`
}

// authFail writes auth service errors with their own mapping.
func (s *Server) authFail(w http.ResponseWriter, r *http.Request, err error) {
	if auth.WriteServiceError(w, err) {
		return
	}
	s.fail(w, r, err)
}

func (s *Server) setupStatus(w http.ResponseWriter, r *http.Request) {
	req, err := s.opts.Auth.SetupRequired(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"setupRequired": req})
}

func (s *Server) setup(w http.ResponseWriter, r *http.Request) {
	var in struct {
		SetupKey    string `json:"setupKey"`
		Username    string `json:"username"`
		DisplayName string `json:"displayName"`
		Password    string `json:"password"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	_, ns, err := s.opts.Auth.CompleteSetup(r.Context(), auth.SetupInput{
		SetupKey: in.SetupKey, Username: in.Username, DisplayName: in.DisplayName, Password: in.Password,
	}, s.opts.Auth.Client(r))
	if err != nil {
		s.authFail(w, r, err)
		return
	}
	s.opts.Auth.SetSessionCookie(w, ns)
	noContent(w)
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	u, ns, err := s.opts.Auth.Login(r.Context(), in.Username, in.Password, s.opts.Auth.Client(r))
	if err != nil {
		s.authFail(w, r, err)
		return
	}
	// End the session the browser still holds (another user's, or a stale
	// one of the same user) before the new cookie replaces it, so that it
	// cannot be used any more.
	if old := s.opts.Auth.SessionToken(r); old != "" && old != ns.Token {
		if err := s.opts.Auth.Logout(r.Context(), old); err != nil {
			_ = s.opts.Auth.Logout(r.Context(), ns.Token)
			s.authFail(w, r, err)
			return
		}
	}
	s.opts.Auth.SetSessionCookie(w, ns)
	writeJSON(w, http.StatusOK, sessionInfo{User: *u, CSRFToken: ns.CSRFToken})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if err := s.opts.Auth.Logout(r.Context(), s.opts.Auth.SessionToken(r)); err != nil {
		s.authFail(w, r, err)
		return
	}
	s.opts.Auth.ClearSessionCookie(w)
	noContent(w)
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	p, _ := auth.PrincipalFrom(r.Context())
	writeJSON(w, http.StatusOK, sessionInfo{User: p.User, CSRFToken: p.CSRFToken})
}

// changePassword lets the signed-in user replace their own password. Every
// other session of the user ends; the current one stays.
func (s *Server) changePassword(w http.ResponseWriter, r *http.Request) {
	var in struct {
		CurrentPassword string `json:"currentPassword"`
		NewPassword     string `json:"newPassword"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	p, _ := auth.PrincipalFrom(r.Context())
	err := s.opts.Auth.ChangePassword(r.Context(), p, s.opts.Auth.SessionToken(r), in.CurrentPassword, in.NewPassword, s.opts.Auth.Client(r))
	if err != nil {
		s.authFail(w, r, err)
		return
	}
	noContent(w)
}

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	users, err := s.opts.Auth.ListUsers(r.Context())
	if err != nil {
		s.authFail(w, r, err)
		return
	}
	if users == nil {
		users = []domain.User{}
	}
	writeJSON(w, http.StatusOK, users)
}

func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Username    string      `json:"username"`
		DisplayName string      `json:"displayName"`
		Password    string      `json:"password"`
		Role        domain.Role `json:"role"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	u, err := s.opts.Auth.CreateUser(r.Context(), auth.Actor(r.Context()), auth.UserInput{
		Username: in.Username, DisplayName: in.DisplayName, Password: in.Password, Role: in.Role,
	})
	if err != nil {
		s.authFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, u)
}

func (s *Server) updateUser(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		DisplayName *string      `json:"displayName"`
		Role        *domain.Role `json:"role"`
		Active      *bool        `json:"active"`
		Password    *string      `json:"password"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	u, err := s.opts.Auth.UpdateUser(r.Context(), auth.Actor(r.Context()), id, auth.UserUpdate{
		DisplayName: in.DisplayName, Role: in.Role, Active: in.Active, Password: in.Password,
	})
	if err != nil {
		s.authFail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.opts.Auth.DeleteUser(r.Context(), auth.Actor(r.Context()), id); err != nil {
		s.authFail(w, r, err)
		return
	}
	noContent(w)
}
