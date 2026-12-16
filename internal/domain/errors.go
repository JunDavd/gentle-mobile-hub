package domain

import "errors"

// Sentinel errors shared across domain ports and adapters.
var (
	ErrNotFound            = errors.New("not found")
	ErrUnsupportedPlatform = errors.New("unsupported platform")
	ErrInvalidInput        = errors.New("invalid input")
	ErrUnauthorized        = errors.New("unauthorized")
	ErrToolUnavailable     = errors.New("required external tool unavailable")
	ErrArtifactTooLarge    = errors.New("artifact exceeds maximum allowed size")
	ErrUnsupportedArtifact = errors.New("unsupported artifact file extension")
)
