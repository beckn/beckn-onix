package signer

import (
	"context"
	"encoding/base64"

	"github.com/beckn-one/beckn-onix/pkg/plugin/implementation/internal/signing"
)

// Config holds the configuration for the signing process.
type Config struct {
}

// Signer implements the Signer interface and handles the signing process.
type Signer struct {
	config *Config
}

// New creates a new Signer instance with the given configuration.
func New(ctx context.Context, config *Config) (*Signer, func() error, error) {
	s := &Signer{config: config}

	return s, nil, nil
}

// Sign generates a digital signature for the provided payload.
func (s *Signer) Sign(ctx context.Context, body []byte, privateKeyBase64 string, createdAt, expiresAt int64) (string, error) {
	signingString, err := signing.SigningString(body, createdAt, expiresAt)
	if err != nil {
		return "", err
	}

	signature, err := signing.Sign([]byte(signingString), privateKeyBase64)
	if err != nil {
		return "", err
	}

	return base64.StdEncoding.EncodeToString(signature), nil
}

// SignAck generates a signature for a synchronous Ack response using the
// NFH-004 §3.4 four-line signing string. If requestSignature is non-empty
// it is appended as the fourth line; otherwise the signing string is the
// same three-line format used by Sign.
func (s *Signer) SignAck(ctx context.Context, ackBody []byte, requestSignature, privateKeyBase64 string, createdAt, expiresAt int64) (string, error) {
	signingString, err := signing.SigningString(ackBody, createdAt, expiresAt)
	if err != nil {
		return "", err
	}
	if requestSignature != "" {
		signingString += "\nrequest-signature: " + requestSignature
	}

	signature, err := signing.Sign([]byte(signingString), privateKeyBase64)
	if err != nil {
		return "", err
	}

	return base64.StdEncoding.EncodeToString(signature), nil
}
