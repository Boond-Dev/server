package domain

import (
	"errors"
	"fmt"
	"net/http"
)

var (
	ErrNotFound     = errors.New("not found")
	ErrUnauthorized = errors.New("unauthorized")
	ErrForbidden    = errors.New("forbidden")
	ErrConflict     = errors.New("conflict")
	ErrValidation   = errors.New("validation")
)

type Error struct {
	Status  int
	Code    any
	Message string
	Err     error
}

func (e *Error) Error() string {
	if e.Err != nil {
		return e.Message + ": " + e.Err.Error()
	}
	return e.Message
}

func (e *Error) Unwrap() error { return e.Err }

func NewError(status int, code any, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

func NewErrorf(status int, code any, format string, args ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

func Validation(field, message string) *Error {
	return &Error{Status: http.StatusBadRequest, Code: field, Message: message, Err: ErrValidation}
}

func NotFound(message string) *Error {
	if message == "" {
		message = "not found"
	}
	return &Error{Status: http.StatusNotFound, Code: -1, Message: message, Err: ErrNotFound}
}

func Unauthorized(message string) *Error {
	if message == "" {
		message = "Unauthorized"
	}
	return &Error{Status: http.StatusUnauthorized, Code: "unauthorized", Message: message, Err: ErrUnauthorized}
}

func Forbidden(message string) *Error {
	if message == "" {
		message = "Forbidden"
	}
	return &Error{Status: http.StatusForbidden, Code: "forbidden", Message: message, Err: ErrForbidden}
}

func Conflict(message string) *Error {
	return &Error{Status: http.StatusConflict, Code: "conflict", Message: message, Err: ErrConflict}
}

func Unsupported(message string) *Error {
	return &Error{Status: http.StatusNotImplemented, Code: "not_implemented", Message: message}
}

func Internal(err error) *Error {
	return &Error{Status: http.StatusInternalServerError, Code: "internal", Message: "Internal server error", Err: err}
}

func AsError(err error) *Error {
	if err == nil {
		return nil
	}
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	if errors.Is(err, ErrNotFound) {
		return NotFound("")
	}
	if errors.Is(err, ErrUnauthorized) {
		return Unauthorized("")
	}
	if errors.Is(err, ErrForbidden) {
		return Forbidden("")
	}
	if errors.Is(err, ErrConflict) {
		return Conflict("")
	}
	return Internal(fmt.Errorf("unhandled: %w", err))
}
