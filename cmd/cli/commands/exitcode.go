package commands

import "errors"

// failCode is what a failed command exits with. A command whose codes mean
// something else changes it before anything can fail.
var failCode = 1

// exitError is an error with an exit code of its own.
type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }

// ExitCode is what the CLI exits with after err.
func ExitCode(err error) int {
	var e *exitError
	if errors.As(err, &e) {
		return e.code
	}
	return failCode
}
