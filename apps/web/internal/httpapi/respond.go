package httpapi

import (
	"encoding/json"
	"net/http"
)

// errorBody 是统一的错误响应结构。
type errorBody struct {
	Error struct {
		Message string `json:"message"`
	} `json:"error"`
}

// writeJSON 输出 JSON 响应。
func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

// writeError 输出统一格式的错误响应。
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, errorBodyOf(message))
}
