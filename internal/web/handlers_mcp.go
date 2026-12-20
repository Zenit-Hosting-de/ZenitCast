package web

import (
	"net/http"
	"strings"

	"github.com/Zenit-Hosting-de/ZenitCast/internal/auth"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/domain"
	"github.com/Zenit-Hosting-de/ZenitCast/internal/mcp"
)

const (
	auditActionMCPProbe  = "mcp.probe"
	auditActionMCPSecret = "mcp.secret"
	auditTargetMCPServer = "mcp_server"
)

func (s *Server) mcpServerID(r *http.Request) (string, error) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" || strings.ContainsAny(id, "/\\\r\n\x00") {
		return "", errNotFound
	}
	if s.opts.Settings != nil {
		if _, ok := s.opts.Settings.Media().MCPServer(id); !ok {
			return "", newError(http.StatusNotFound, "not_found", "Diesen MCP-Server gibt es nicht.")
		}
	}
	return id, nil
}

func (s *Server) listMCPServers(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	servers := svc.ListMCPServers(r.Context())
	if servers == nil {
		servers = []domain.MCPServerStatus{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"servers": servers})
}

func (s *Server) probeMCPServer(w http.ResponseWriter, r *http.Request) {
	svc := s.requireMedia(w, r)
	if svc == nil {
		return
	}
	if !s.allowMCPProbe(w, r) {
		return
	}
	id, err := s.mcpServerID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	status, err := svc.ProbeMCPServer(r.Context(), id)
	if err != nil {
		s.mediaFail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionMCPProbe, auditTargetMCPServer, id,
		map[string]any{"healthy": status.Healthy, "toolCount": len(status.Tools)})
	writeJSON(w, http.StatusOK, status)
}

func isDisallowedMCPEnvKey(key string) bool {
	upper := strings.ToUpper(key)
	switch upper {
	case "PATH", "HOME", "USERPROFILE", "TMPDIR", "TEMP", "TMP",
		"COMSPEC", "PATHEXT", "SYSTEMROOT", "NODE_OPTIONS", "NODE_PATH",
		"ELECTRON_RUN_AS_NODE", "HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY",
		"NO_PROXY", "SSL_CERT_FILE", "SSL_CERT_DIR", "GIT_SSH_COMMAND",
		"GIT_EXEC_PATH", "SHELLOPTS", "PS4", "CDPATH",
		"RUBYOPT", "PERL5OPT", "BASH_ENV", "ENV", "IFS", "GCONV_PATH":
		return true
	}
	for _, prefix := range []string{"LD_", "DYLD_", "PYTHON", "NPM_CONFIG_", "GIT_CONFIG_", "BASH_FUNC_"} {
		if strings.HasPrefix(upper, prefix) {
			return true
		}
	}
	return false
}

func (s *Server) putMCPSecret(w http.ResponseWriter, r *http.Request) {
	if s.requireMedia(w, r) == nil {
		return
	}
	id, err := s.mcpServerID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var in struct {
		Token   string            `json:"token,omitempty"`
		Headers map[string]string `json:"headers,omitempty"`
		Env     map[string]string `json:"env,omitempty"`
	}
	if err := s.decode(w, r, &in); err != nil {
		s.fail(w, r, err)
		return
	}
	token := strings.TrimSpace(in.Token)
	if len(token) > maxMediaSecretLen || strings.ContainsAny(token, "\r\n\x00") {
		s.fail(w, r, invalid("token", "Ungültiges Token."))
		return
	}
	headers := make(map[string]string, len(in.Headers))
	for k, v := range in.Headers {
		k = strings.TrimSpace(k)
		if k == "" || strings.ContainsAny(k, "\r\n\x00:") || len(v) > maxMediaSecretLen || strings.ContainsAny(v, "\r\n\x00") {
			s.fail(w, r, invalid("headers", "Ungültiger Header-Eintrag."))
			return
		}
		headers[k] = v
	}
	env := make(map[string]string, len(in.Env))
	for k, v := range in.Env {
		k = strings.TrimSpace(k)
		if k == "" || strings.ContainsAny(k, "=\r\n\x00") || len(v) > maxMediaSecretLen || strings.ContainsAny(v, "\x00") {
			s.fail(w, r, invalid("env", "Ungültiger Umgebungsvariablen-Eintrag."))
			return
		}
		if isDisallowedMCPEnvKey(k) {
			s.fail(w, r, invalid("env", "Diese Umgebungsvariable ist nicht erlaubt."))
			return
		}
		env[k] = v
	}
	if token == "" && len(headers) == 0 && len(env) == 0 {
		s.fail(w, r, invalid("token", "Gib mindestens ein Token, einen Header oder eine Umgebungsvariable an."))
		return
	}
	sec := mcp.ServerSecret{Token: token, Headers: headers, Env: env}
	if err := s.vault.SetMCPSecret(r.Context(), id, sec); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionMCPSecret, auditTargetMCPServer, id,
		map[string]any{"set": true, "hasToken": token != "", "headerCount": len(headers), "envCount": len(env)})
	noContent(w)
}

func (s *Server) deleteMCPSecret(w http.ResponseWriter, r *http.Request) {
	if s.requireMedia(w, r) == nil {
		return
	}
	id, err := s.mcpServerID(r)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.vault.DeleteMCPSecret(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	_ = s.opts.Audit.Log(r.Context(), auth.Actor(r.Context()), auditActionMCPSecret, auditTargetMCPServer, id,
		map[string]any{"set": false})
	noContent(w)
}
