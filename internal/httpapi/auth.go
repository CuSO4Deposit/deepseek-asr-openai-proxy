package httpapi

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/cuso4d/openai-asr-gateway/internal/openai"
)

func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) (string, bool) {
	token := tokenFromRequest(r)

	if len(s.cfg.ProxyTokens) > 0 {
		if !tokenAllowed(token, s.cfg.ProxyTokens) {
			s.writeUnauthorized(w)
			return "", false
		}
	}

	if s.cfg.PassthroughAuth {
		if strings.TrimSpace(token) == "" {
			s.writeUnauthorized(w)
			return "", false
		}
		return token, true
	}

	return s.cfg.DeepSeekAPIKey, true
}

func (s *Server) writeUnauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", "Bearer")
	openai.WriteError(w, http.StatusUnauthorized, openai.TypeInvalidRequest, openai.CodeInvalidAPIKey, "",
		"Missing or invalid API key.")
}

func tokenFromRequest(r *http.Request) string {
	auth := strings.TrimSpace(r.Header.Get("Authorization"))
	if auth != "" {
		parts := strings.Fields(auth)
		if len(parts) == 2 && strings.EqualFold(parts[0], "Bearer") {
			return strings.TrimSpace(parts[1])
		}
	}
	return strings.TrimSpace(r.URL.Query().Get("api_key"))
}

func tokenAllowed(token string, allowed []string) bool {
	if token == "" {
		return false
	}
	for _, candidate := range allowed {
		if subtle.ConstantTimeCompare([]byte(token), []byte(candidate)) == 1 {
			return true
		}
	}
	return false
}
