package seal

import "crypto/sha256"

// Seal digests b.
func Seal(b []byte) [32]byte { return sha256.Sum256(b) }
