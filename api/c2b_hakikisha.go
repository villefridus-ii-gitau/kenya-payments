package api

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	// C2BHakikishaTokenPath exchanges Safaricom's Basic credentials for a token.
	C2BHakikishaTokenPath = "/oauth2/v1/generate"
	// C2BHakikishaLookupPath resolves an account name for an authenticated request.
	C2BHakikishaLookupPath = "/api/v1/c2b/hakikisha/name-lookup"

	c2bHakikishaBodyLimit    = 4 << 10
	c2bHakikishaTokenPayload = 8 + 16 // expiration in Unix milliseconds and a random nonce
	c2bHakikishaTokenSize    = c2bHakikishaTokenPayload + sha256.Size
)

// C2BHakikishaConfig binds a C2B Hakikisha handler to one merchant shortcode.
type C2BHakikishaConfig struct {
	ShortCode string
	Username  string
	Password  string
	// TokenKey contains at least 32 cryptographically random bytes. Replicas
	// for this shortcode share the same key and credentials.
	TokenKey []byte
	// TokenTTL defaults to five minutes and accepts whole seconds up to one hour.
	TokenTTL time.Duration
	// ResolveAccountName returns the name for the supplied account number.
	// Scope the resolver to this tenant and shortcode. An empty name with no
	// error means the account is unknown or ineligible.
	ResolveAccountName func(ctx context.Context, accountNumber string) (string, error)
}

type c2bHakikisha struct {
	shortCode    string
	usernameHash [sha256.Size]byte
	passwordHash [sha256.Size]byte
	tokenKey     [sha256.Size]byte
	tokenTTL     time.Duration
	resolve      func(context.Context, string) (string, error)
}

// NewC2BHakikishaHandler serves the partner-hosted token and name-lookup
// endpoints. Mount it behind HTTPS, with one configuration per shortcode.
func NewC2BHakikishaHandler(cfg C2BHakikishaConfig) (http.Handler, error) {
	h, err := newC2BHakikisha(cfg)
	if err != nil {
		return nil, err
	}
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+C2BHakikishaTokenPath, h.serveToken)
	mux.HandleFunc("POST "+C2BHakikishaLookupPath, h.serveLookup)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if w == nil || r == nil {
			return
		}
		if r.URL == nil {
			r.URL = &url.URL{}
		}
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Pragma", "no-cache")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// Method mismatches get the endpoint's JSON error shape, not
		// ServeMux's plaintext 405.
		if r.Method != http.MethodPost {
			switch r.URL.Path {
			case C2BHakikishaTokenPath:
				w.Header().Set("Allow", http.MethodPost)
				writeHakikishaAuthError(w, http.StatusMethodNotAllowed, "POST required")
				return
			case C2BHakikishaLookupPath:
				w.Header().Set("Allow", http.MethodPost)
				writeHakikishaLookupError(w, http.StatusMethodNotAllowed, "", "POST required")
				return
			}
		}
		mux.ServeHTTP(w, r)
	}), nil
}

func newC2BHakikisha(cfg C2BHakikishaConfig) (*c2bHakikisha, error) {
	switch {
	case len(cfg.ShortCode) == 0 || len(cfg.ShortCode) > 12 || strings.Trim(cfg.ShortCode, "0123456789") != "":
		return nil, errors.New("C2B Hakikisha requires a numeric shortcode")
	case strings.TrimSpace(cfg.Username) == "" || strings.Contains(cfg.Username, ":") || strings.TrimSpace(cfg.Password) == "":
		return nil, errors.New("C2B Hakikisha requires Basic Auth credentials")
	case len(cfg.TokenKey) < sha256.Size:
		return nil, errors.New("C2B Hakikisha requires a token key of at least 32 bytes")
	case cfg.ResolveAccountName == nil:
		return nil, errors.New("C2B Hakikisha requires an account name resolver")
	case cfg.TokenTTL < 0 || cfg.TokenTTL > time.Hour || cfg.TokenTTL%time.Second != 0:
		return nil, errors.New("C2B Hakikisha token TTL must be whole seconds up to one hour")
	}
	if cfg.TokenTTL == 0 {
		cfg.TokenTTL = 5 * time.Minute
	}
	h := &c2bHakikisha{
		shortCode: cfg.ShortCode, tokenTTL: cfg.TokenTTL, resolve: cfg.ResolveAccountName,
		usernameHash: sha256.Sum256([]byte(cfg.Username)),
		passwordHash: sha256.Sum256([]byte(cfg.Password)),
	}
	// Scope tokens to these credentials and this shortcode even when a key
	// is shared by several mounts. Rotating either credential revokes tokens.
	mac := hmac.New(sha256.New, cfg.TokenKey)
	_, _ = io.WriteString(mac, "kenyapayments/c2b-hakikisha/v1/"+cfg.ShortCode)
	_, _ = mac.Write(h.usernameHash[:])
	_, _ = mac.Write(h.passwordHash[:])
	copy(h.tokenKey[:], mac.Sum(nil))
	return h, nil
}

func (h *c2bHakikisha) serveToken(w http.ResponseWriter, r *http.Request) {
	user, password, ok := r.BasicAuth()
	userHash, passwordHash := sha256.Sum256([]byte(user)), sha256.Sum256([]byte(password))
	valid := subtle.ConstantTimeCompare(h.usernameHash[:], userHash[:]) & subtle.ConstantTimeCompare(h.passwordHash[:], passwordHash[:])
	if !ok || len(r.Header.Values("Authorization")) != 1 || valid != 1 {
		w.Header().Set("WWW-Authenticate", `Basic realm="C2B Hakikisha"`)
		writeHakikishaAuthError(w, http.StatusUnauthorized, "Client credentials are invalid")
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if grants := query["grant_type"]; err != nil || len(grants) != 1 || grants[0] != "client_credentials" {
		writeHakikishaAuthError(w, http.StatusBadRequest, "grant_type must be client_credentials")
		return
	}
	token, err := h.issueToken(time.Now())
	if err != nil {
		writeHakikishaAuthError(w, http.StatusInternalServerError, "Internal server error")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"access_token": token,
		"expires_in":   strconv.FormatInt(int64(h.tokenTTL/time.Second), 10),
	})
}

func (h *c2bHakikisha) issueToken(now time.Time) (string, error) {
	var raw [c2bHakikishaTokenSize]byte
	binary.BigEndian.PutUint64(raw[:8], uint64(now.Add(h.tokenTTL).UnixMilli()))
	if _, err := rand.Read(raw[8:c2bHakikishaTokenPayload]); err != nil {
		return "", err
	}
	copy(raw[c2bHakikishaTokenPayload:], h.signToken(raw[:c2bHakikishaTokenPayload]))
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

func (h *c2bHakikisha) signToken(payload []byte) []byte {
	mac := hmac.New(sha256.New, h.tokenKey[:])
	_, _ = mac.Write(payload)
	return mac.Sum(nil)
}

func (h *c2bHakikisha) validToken(token string, now time.Time) bool {
	if len(token) != base64.RawURLEncoding.EncodedLen(c2bHakikishaTokenSize) {
		return false
	}
	var raw [c2bHakikishaTokenSize]byte
	n, err := base64.RawURLEncoding.Strict().Decode(raw[:], []byte(token))
	if err != nil || n != len(raw) {
		return false
	}
	if !hmac.Equal(h.signToken(raw[:c2bHakikishaTokenPayload]), raw[c2bHakikishaTokenPayload:]) {
		return false
	}
	return now.UnixMilli() < int64(binary.BigEndian.Uint64(raw[:8]))
}

type hakikishaLookup struct {
	RequestID     string `json:"requestId"`
	Timestamp     string `json:"timestamp"`
	AccountNumber string `json:"accountNumber"`
	ShortCode     string `json:"shortcode"`
}

func (h *c2bHakikisha) serveLookup(w http.ResponseWriter, r *http.Request) {
	auth := r.Header.Values("Authorization")
	scheme, token, _ := strings.Cut(r.Header.Get("Authorization"), " ")
	if len(auth) != 1 || !strings.EqualFold(scheme, "Bearer") || !h.validToken(strings.TrimSpace(token), time.Now()) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="C2B Hakikisha"`)
		writeHakikishaAuthError(w, http.StatusUnauthorized, "Missing or invalid access token")
		return
	}
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		writeHakikishaLookupError(w, http.StatusUnsupportedMediaType, "", "application/json is required")
		return
	}
	if r.Body == nil {
		writeHakikishaLookupError(w, http.StatusBadRequest, "", "Invalid request body")
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, c2bHakikishaBodyLimit)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			writeHakikishaLookupError(w, http.StatusRequestEntityTooLarge, "", "Request body too large")
		} else {
			writeHakikishaLookupError(w, http.StatusBadRequest, "", "Invalid request body")
		}
		return
	}
	var req hakikishaLookup
	strict := json.NewDecoder(bytes.NewReader(raw))
	strict.DisallowUnknownFields()
	if !utf8.Valid(raw) || rejectDuplicateKeys(raw) != nil || strict.Decode(&req) != nil || strict.Decode(&struct{}{}) != io.EOF {
		writeHakikishaLookupError(w, http.StatusBadRequest, "", "Invalid JSON")
		return
	}
	req.RequestID = strings.TrimSpace(req.RequestID)
	req.Timestamp = strings.TrimSpace(req.Timestamp)
	req.AccountNumber = strings.TrimSpace(req.AccountNumber)
	req.ShortCode = strings.TrimSpace(req.ShortCode)
	if !validHakikishaText(req.RequestID, 128) {
		writeHakikishaLookupError(w, http.StatusUnprocessableEntity, "", "Missing or invalid requestId")
		return
	}
	if !validHakikishaText(req.Timestamp, 64) || strings.Trim(req.Timestamp, "0123456789") != "" ||
		!validHakikishaText(req.AccountNumber, 256) || req.ShortCode == "" {
		writeHakikishaLookupError(w, http.StatusUnprocessableEntity, req.RequestID, "Missing or invalid required fields")
		return
	}
	if req.ShortCode != h.shortCode {
		writeHakikishaLookupError(w, http.StatusBadRequest, req.RequestID, "Invalid shortcode")
		return
	}
	name, err := h.resolve(r.Context(), req.AccountNumber)
	switch {
	case err != nil:
		writeHakikishaLookupError(w, http.StatusInternalServerError, req.RequestID, "Internal server error")
	case name == "":
		writeHakikishaLookupError(w, http.StatusBadRequest, req.RequestID, "Invalid account number")
	case !validHakikishaText(name, 256):
		writeHakikishaLookupError(w, http.StatusInternalServerError, req.RequestID, "Internal server error")
	default:
		writeJSON(w, http.StatusOK, struct {
			hakikishaLookup
			AccountName string `json:"accountName"`
		}{req, name})
	}
}

func validHakikishaText(value string, limit int) bool {
	return len(value) <= limit && utf8.ValidString(value) && strings.TrimSpace(value) != "" &&
		strings.IndexFunc(value, unicode.IsControl) == -1
}

func writeHakikishaAuthError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"errorCode": strconv.Itoa(status), "errorMessage": msg})
}

func writeHakikishaLookupError(w http.ResponseWriter, status int, requestID, msg string) {
	writeJSON(w, status, struct {
		RequestID    string `json:"requestId,omitempty"`
		ErrorMessage string `json:"errorMessage"`
	}{requestID, msg})
}
