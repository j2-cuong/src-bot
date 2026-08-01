// Package adminapi exposes authenticated account and bot-control operations.
package adminapi

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode/utf8"
)

const defaultMaxBodyBytes int64 = 16 * 1024

var (
	// ErrNotFound lets a Backend report an unknown account or role.
	ErrNotFound = errors.New("admin API resource not found")
	// ErrConflict lets a Backend report an operation rejected by current state.
	ErrConflict = errors.New("admin API operation conflict")
)

// Account is the credential-free account view returned by the admin API.
type Account struct {
	Username string `json:"username"`
	Role     string `json:"role"`
	Gender   string `json:"gender"`
	State    string `json:"state,omitempty"`
}

// Backend connects the transport package to the bot manager and credential
// store. Implementations must honor ctx cancellation and must never return
// plaintext passwords through ListAccounts.
type Backend interface {
	ListAccounts(ctx context.Context) ([]Account, error)
	LoginRole(ctx context.Context, role string) error
	ChangeAccountPassword(ctx context.Context, username, newPassword string) error
}

// Config contains HTTP authentication and request-size settings.
type Config struct {
	Username     string
	Password     string
	MaxBodyBytes int64
}

// New builds an http.Handler without starting a listener. Callers remain in
// control of http.Server read, write, header, and idle timeouts.
func New(config Config, backend Backend) (http.Handler, error) {
	config.Username = strings.TrimSpace(config.Username)
	if config.Username == "" {
		return nil, errors.New("admin API username is required")
	}
	if config.Password == "" {
		return nil, errors.New("admin API password is required")
	}
	if config.MaxBodyBytes < 0 {
		return nil, errors.New("admin API body limit cannot be negative")
	}
	if config.MaxBodyBytes == 0 {
		config.MaxBodyBytes = defaultMaxBodyBytes
	}
	if backend == nil {
		return nil, errors.New("admin API backend is required")
	}

	handler := &apiHandler{
		backend:      backend,
		usernameHash: sha256.Sum256([]byte(config.Username)),
		passwordHash: sha256.Sum256([]byte(config.Password)),
		maxBodyBytes: config.MaxBodyBytes,
	}
	mux := http.NewServeMux()
	mux.Handle("GET /healthz", handler.authenticate(http.HandlerFunc(handler.health)))
	mux.Handle("GET /v1/accounts", handler.authenticate(http.HandlerFunc(handler.accounts)))
	mux.Handle("POST /v1/bots/login", handler.authenticate(http.HandlerFunc(handler.login)))
	mux.Handle("PUT /v1/accounts/password", handler.authenticate(http.HandlerFunc(handler.changePassword)))
	return securityHeaders(mux), nil
}

type apiHandler struct {
	backend      Backend
	usernameHash [sha256.Size]byte
	passwordHash [sha256.Size]byte
	maxBodyBytes int64
}

type loginRequest struct {
	Role string `json:"role"`
}

type changePasswordRequest struct {
	Username    string `json:"username"`
	NewPassword string `json:"new_password"`
}

func (handler *apiHandler) health(writer http.ResponseWriter, _ *http.Request) {
	writeJSON(writer, http.StatusOK, map[string]string{"status": "ok"})
}

func (handler *apiHandler) accounts(writer http.ResponseWriter, request *http.Request) {
	result, err := handler.backend.ListAccounts(request.Context())
	if err != nil {
		writeAPIError(writer, http.StatusInternalServerError, "backend_error")
		return
	}
	if result == nil {
		result = []Account{}
	}
	writeJSON(writer, http.StatusOK, map[string][]Account{"accounts": result})
}

func (handler *apiHandler) login(writer http.ResponseWriter, request *http.Request) {
	var input loginRequest
	if !handler.decodeJSON(writer, request, &input) {
		return
	}
	input.Role = strings.TrimSpace(input.Role)
	if input.Role == "" || len(input.Role) > 31 || strings.IndexByte(input.Role, 0) >= 0 {
		writeAPIError(writer, http.StatusBadRequest, "invalid_role")
		return
	}
	if err := handler.backend.LoginRole(request.Context(), input.Role); err != nil {
		writeBackendError(writer, err, "login_rejected")
		return
	}
	writeJSON(writer, http.StatusAccepted, map[string]string{"status": "accepted", "role": input.Role})
}

func (handler *apiHandler) changePassword(writer http.ResponseWriter, request *http.Request) {
	var input changePasswordRequest
	if !handler.decodeJSON(writer, request, &input) {
		return
	}
	input.Username = strings.TrimSpace(input.Username)
	passwordLength := utf8.RuneCountInString(input.NewPassword)
	if input.Username == "" {
		writeAPIError(writer, http.StatusBadRequest, "invalid_username")
		return
	}
	if passwordLength < 6 || passwordLength > 36 {
		writeAPIError(writer, http.StatusBadRequest, "invalid_password")
		return
	}
	if err := handler.backend.ChangeAccountPassword(request.Context(), input.Username, input.NewPassword); err != nil {
		writeBackendError(writer, err, "password_change_rejected")
		return
	}
	writeJSON(writer, http.StatusOK, map[string]string{"status": "ok", "username": input.Username})
}

func (handler *apiHandler) authenticate(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		username, password, ok := request.BasicAuth()
		usernameHash := sha256.Sum256([]byte(username))
		passwordHash := sha256.Sum256([]byte(password))
		usernameMatches := subtle.ConstantTimeCompare(usernameHash[:], handler.usernameHash[:])
		passwordMatches := subtle.ConstantTimeCompare(passwordHash[:], handler.passwordHash[:])
		if !ok || usernameMatches != 1 || passwordMatches != 1 {
			writer.Header().Set("WWW-Authenticate", `Basic realm="bot-admin", charset="UTF-8"`)
			writeAPIError(writer, http.StatusUnauthorized, "unauthorized")
			return
		}
		next.ServeHTTP(writer, request)
	})
}

func (handler *apiHandler) decodeJSON(writer http.ResponseWriter, request *http.Request, destination any) bool {
	mediaType, _, err := mime.ParseMediaType(request.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeAPIError(writer, http.StatusUnsupportedMediaType, "content_type_must_be_json")
		return false
	}

	request.Body = http.MaxBytesReader(writer, request.Body, handler.maxBodyBytes)
	decoder := json.NewDecoder(request.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(destination); err != nil {
		var maxBytesError *http.MaxBytesError
		if errors.As(err, &maxBytesError) {
			writeAPIError(writer, http.StatusRequestEntityTooLarge, "request_too_large")
			return false
		}
		writeAPIError(writer, http.StatusBadRequest, "invalid_json")
		return false
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		writeAPIError(writer, http.StatusBadRequest, "invalid_json")
		return false
	}
	return true
}

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Cache-Control", "no-store")
		writer.Header().Set("X-Content-Type-Options", "nosniff")
		writer.Header().Set("X-Frame-Options", "DENY")
		next.ServeHTTP(writer, request)
	})
}

func writeAPIError(writer http.ResponseWriter, status int, code string) {
	writeJSON(writer, status, map[string]string{"error": code})
}

func writeBackendError(writer http.ResponseWriter, err error, conflictCode string) {
	switch {
	case errors.Is(err, ErrNotFound):
		writeAPIError(writer, http.StatusNotFound, "not_found")
	case errors.Is(err, ErrConflict):
		writeAPIError(writer, http.StatusConflict, conflictCode)
	default:
		writeAPIError(writer, http.StatusInternalServerError, "backend_error")
	}
}

func writeJSON(writer http.ResponseWriter, status int, value any) {
	writer.Header().Set("Content-Type", "application/json; charset=utf-8")
	writer.WriteHeader(status)
	_ = json.NewEncoder(writer).Encode(value)
}
