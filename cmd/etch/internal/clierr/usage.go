// Package clierr distinguishes command usage errors from failed operations.
package clierr

// Usage reports invalid arguments (exit status 2).
type Usage string

func (e Usage) Error() string { return string(e) }
