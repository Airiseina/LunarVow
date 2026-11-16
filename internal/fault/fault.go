// Package fault defines safe errors that can be shown to operators.
package fault

import "errors"

type Code string

const (
	Config    Code = "invalid_config"
	Database  Code = "database_unavailable"
	Migration Code = "migration_failed"
	HTTP      Code = "http_failed"
	Internal  Code = "internal_error"
)

type Error struct {
	Code   Code
	Detail string
}

func (e *Error) Error() string { return e.Detail }

func New(code Code, detail string) error {
	return &Error{Code: code, Detail: detail}
}

// Public does not forward arbitrary driver errors, URLs, or remote response bodies.
func Public(err error) (Code, string) {
	var safe *Error
	if errors.As(err, &safe) {
		return safe.Code, safe.Detail
	}
	return Internal, "unexpected failure"
}
