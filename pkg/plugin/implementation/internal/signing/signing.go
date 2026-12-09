// Package signing holds the Beckn signing primitives: the signing string over
// a body and the ed25519 signature of it. The signer plugin and the registry
// plugin (for signed lookups) both use it, so the two cannot drift apart and
// neither plugin package has to import the other.
package signing

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"fmt"

	"golang.org/x/crypto/blake2b"
)

// SigningString generates a signing string using BLAKE-512 hashing.
func SigningString(payload []byte, createdAt, expiresAt int64) (string, error) {
	hasher, _ := blake2b.New512(nil)

	_, err := hasher.Write(payload)
	if err != nil {
		return "", fmt.Errorf("failed to hash payload: %w", err)
	}

	hashSum := hasher.Sum(nil)
	digestB64 := base64.StdEncoding.EncodeToString(hashSum)

	return fmt.Sprintf("(created): %d\n(expires): %d\ndigest: BLAKE-512=%s", createdAt, expiresAt, digestB64), nil
}

// Sign signs the given signing string using the provided private key.
func Sign(signingString []byte, privateKeyBase64 string) ([]byte, error) {
	privateKeyBytes, err := base64.StdEncoding.DecodeString(privateKeyBase64)
	if err != nil {
		return nil, fmt.Errorf("error decoding private key: %w", err)
	}

	if len(privateKeyBytes) != ed25519.SeedSize {
		return nil, errors.New("invalid seed length")
	}

	// Generate the private key from the seed
	privateKey := ed25519.NewKeyFromSeed(privateKeyBytes)
	return ed25519.Sign(privateKey, signingString), nil
}
