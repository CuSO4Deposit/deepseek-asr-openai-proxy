package openai

import (
	"encoding/json"
	"net/http"
)

func WriteError(w http.ResponseWriter, status int, typ, code, param, message string) {
	var p any
	if param != "" {
		p = param
	}
	WriteJSON(w, status, ErrorResponse{Error: ErrorDetail{
		Message: message,
		Type:    typ,
		Param:   p,
		Code:    code,
	}})
}

func WriteJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}
