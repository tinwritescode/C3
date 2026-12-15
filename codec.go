package c3

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

// DefaultMaxBodyBytes caps incoming JSON request payloads at 1 MiB to protect
// handlers from unbounded memory usage.
const DefaultMaxBodyBytes int64 = 1 << 20

// Validatable can be implemented by request DTOs to perform self-validation
// immediately after decoding.
type Validatable interface {
	Validate() error
}

// Codec defines the serialization seam between HTTP payloads and Go structs.
type Codec interface {
	Decode(w http.ResponseWriter, r *http.Request, dst any) error
	Encode(w http.ResponseWriter, status int, v any) error
}

// JSONCodec is C3's default Codec implementation.
// It centralizes body-size enforcement, strict JSON decoding, error translation,
// and DTO validation in one place (DRY).
type JSONCodec struct {
	MaxBodyBytes          int64
	DisallowUnknownFields bool
}

// NewJSONCodec returns a JSONCodec with safe production defaults.
func NewJSONCodec() *JSONCodec {
	return &JSONCodec{
		MaxBodyBytes:          DefaultMaxBodyBytes,
		DisallowUnknownFields: true,
	}
}

// Decode parses a JSON request body into dst and calls dst.Validate() if
// implemented. All syntax/type/size failures are mapped to client-safe HTTPError values.
func (j *JSONCodec) Decode(w http.ResponseWriter, r *http.Request, dst any) error {
	if r.Body == nil {
		return ErrBadRequest("request body is required")
	}

	limit := j.MaxBodyBytes
	if limit <= 0 {
		limit = DefaultMaxBodyBytes
	}

	body := http.MaxBytesReader(w, r.Body, limit)
	dec := json.NewDecoder(body)
	if j.DisallowUnknownFields {
		dec.DisallowUnknownFields()
	}

	if err := dec.Decode(dst); err != nil {
		return mapDecodeError(err, limit)
	}

	// Reject requests with unexpected trailing JSON values.
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return ErrBadRequest("request body must contain a single JSON object")
	}

	if validatable, ok := dst.(Validatable); ok {
		if err := validatable.Validate(); err != nil {
			var httpErr *HTTPError
			if errors.As(err, &httpErr) {
				return httpErr
			}
			return ErrValidation(err.Error(), nil)
		}
	}

	return nil
}

// Encode serializes v as JSON and writes the HTTP status and Content-Type header.
func (j *JSONCodec) Encode(w http.ResponseWriter, status int, v any) error {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if v == nil || status == http.StatusNoContent {
		return nil
	}
	return json.NewEncoder(w).Encode(v)
}

func mapDecodeError(err error, limit int64) error {
	var syntaxErr *json.SyntaxError
	var typeErr *json.UnmarshalTypeError
	var maxBytesErr *http.MaxBytesError

	switch {
	case errors.As(err, &maxBytesErr):
		return NewError(http.StatusRequestEntityTooLarge, "payload_too_large",
			fmt.Sprintf("request body must not exceed %d bytes", limit))
	case errors.Is(err, io.EOF):
		return ErrBadRequest("request body must not be empty")
	case errors.Is(err, io.ErrUnexpectedEOF):
		return ErrBadRequest("request body contains malformed JSON")
	case errors.As(err, &syntaxErr):
		return ErrBadRequest(fmt.Sprintf("malformed JSON at character %d", syntaxErr.Offset))
	case errors.As(err, &typeErr):
		if typeErr.Field != "" {
			return ErrBadRequest(fmt.Sprintf("invalid value type for field %q", typeErr.Field))
		}
		return ErrBadRequest(fmt.Sprintf("invalid value type at character %d", typeErr.Offset))
	default:
		return ErrBadRequest(err.Error())
	}
}
