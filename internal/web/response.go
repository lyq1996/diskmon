package web

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"strings"

	"github.com/lyq1996/diskmon/internal/logx"
)

const (
	maxJSONBodyBytes   = 1 << 20
	maxRequestIDLength = 64
)

type requestIDCtxKey struct{}

type apiError struct {
	Code      string `json:"code"`
	Message   string `json:"message"`
	RequestID string `json:"request_id,omitempty"`
}

type apiResponse struct {
	Data  interface{} `json:"data,omitempty"`
	Error *apiError   `json:"error,omitempty"`
}

func isSafeRequestID(v string) bool {
	if len(v) == 0 || len(v) > maxRequestIDLength {
		return false
	}
	for i := 0; i < len(v); i++ {
		c := v[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '-' || c == '_' || c == '.'
		if !ok {
			return false
		}
	}
	return true
}

func generateRequestID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err != nil {
		return ""
	}
	return fmt.Sprintf("%x", b[:])
}

func withRequestID(r *http.Request) (*http.Request, string) {
	rid := strings.TrimSpace(r.Header.Get("X-Request-ID"))
	if !isSafeRequestID(rid) {
		rid = generateRequestID()
	}
	ctx := context.WithValue(r.Context(), requestIDCtxKey{}, rid)
	return r.WithContext(ctx), rid
}

func requestIDFrom(r *http.Request) string {
	if r == nil {
		return ""
	}
	if rid, ok := r.Context().Value(requestIDCtxKey{}).(string); ok && rid != "" {
		return rid
	}
	if rid := strings.TrimSpace(r.Header.Get("X-Request-ID")); isSafeRequestID(rid) {
		return rid
	}
	return generateRequestID()
}

func writeAPI(w http.ResponseWriter, code int, payload apiResponse) {
	data, err := json.Marshal(payload)
	if err != nil {
		logx.Errorf("web: marshal API response failed status=%d err=%v", code, err)
		code = http.StatusInternalServerError
		data = []byte(`{"error":{"code":"INTERNAL","message":"internal server error"}}`)
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_, _ = w.Write(data)
}

func jsonError(w http.ResponseWriter, r *http.Request, message string, code int, errCode string) {
	rid := requestIDFrom(r)
	logx.Warnf("web: api error request_id=%s method=%s path=%q code=%s status=%d message=%q", rid, r.Method, r.URL.Path, errCode, code, message)
	writeAPI(w, code, apiResponse{
		Error: &apiError{
			Code:      errCode,
			Message:   message,
			RequestID: rid,
		},
	})
}

func requireMethod(w http.ResponseWriter, r *http.Request, allowed string) bool {
	if r.Method != allowed {
		w.Header().Set("Allow", allowed)
		jsonError(w, r, "method not allowed", http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED")
		return false
	}
	return true
}

func readJSONBody(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	ct := strings.TrimSpace(r.Header.Get("Content-Type"))
	mediaType, _, err := mime.ParseMediaType(ct)
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		jsonError(w, r, "content-type must be application/json", http.StatusUnsupportedMediaType, "INVALID_CONTENT_TYPE")
		return nil, false
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxJSONBodyBytes)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		var maxErr *http.MaxBytesError
		if errors.As(err, &maxErr) {
			jsonError(w, r, "request body too large", http.StatusRequestEntityTooLarge, "PAYLOAD_TOO_LARGE")
			return nil, false
		}
		jsonError(w, r, "invalid request body", http.StatusBadRequest, "INVALID_ARGUMENT")
		return nil, false
	}
	return body, true
}

func decodeStrictJSON(data []byte, dst interface{}) error {
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(dst); err != nil {
		return err
	}
	if err := dec.Decode(&struct{}{}); err == nil {
		return errors.New("trailing JSON data")
	} else if err != io.EOF {
		return err
	}
	return nil
}
