package teams

import (
	"context"
	"crypto/rsa"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// The ages of the signing keys. They are read again once they are older than
// refresh, and nothing is accepted with keys that are older than oldest,
// because Microsoft withdraws a key by no longer publishing it.
//
// ref: https://learn.microsoft.com/en-us/azure/bot-service/rest-api/bot-framework-rest-connector-authentication
const (
	refresh = 12 * time.Hour
	oldest  = 24 * time.Hour
)

// pause is the least time between two reads that a request with an unknown key
// causes, or that follow a failed one. Anybody can send such requests.
const pause = time.Minute

// signer is a key of Microsoft's with the services it signs for.
type signer struct {
	key          *rsa.PublicKey
	endorsements []string
}

// keys are the signing keys Microsoft publishes.
type keys struct {
	metadata string
	http     *http.Client
	now      func() time.Time

	// reading lets one request read the keys while others use the known ones.
	reading sync.Mutex

	mu      sync.RWMutex
	signers map[string]signer
	readAt  time.Time
	// strangerAt is when an unknown key last had the keys read, and failedAt
	// when a read last failed.
	strangerAt, failedAt time.Time
}

// errKeys reports that no key can be trusted at the moment.
var errKeys = errors.New("Microsoft's signing keys can't be read") //nolint:staticcheck // a name

func (k *keys) known(id string) (signer, bool, time.Duration) {
	k.mu.RLock()
	defer k.mu.RUnlock()
	s, ok := k.signers[id]
	return s, ok, k.now().Sub(k.readAt)
}

// find is the key id, false when Microsoft publishes none of that name.
func (k *keys) find(ctx context.Context, id string) (signer, bool, error) {
	s, ok, age := k.known(id)
	if ok && age < refresh {
		return s, true, nil
	}
	k.reading.Lock()
	defer k.reading.Unlock()
	// Another request may have read them meanwhile.
	s, ok, age = k.known(id)
	if ok && age < refresh {
		return s, true, nil
	}
	err := k.read(ctx, age < refresh)
	s, ok, age = k.known(id)
	if age >= oldest {
		return signer{}, false, errors.Join(errKeys, err)
	}
	return s, ok, nil
}

// read reads the keys, unless that was tried a moment ago. A stranger is a read
// that only an unknown key asks for.
func (k *keys) read(ctx context.Context, stranger bool) error {
	now := k.now()
	if now.Sub(k.failedAt) < pause || stranger && now.Sub(k.strangerAt) < pause {
		return nil
	}
	if stranger {
		k.strangerAt = now
	}
	signers, err := k.fetch(ctx)
	if err != nil {
		k.failedAt = now
		return err
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	k.signers, k.readAt = signers, now
	return nil
}

func (k *keys) fetch(ctx context.Context) (map[string]signer, error) {
	//nolint:tagliatelle // OpenID's names
	var metadata struct {
		Keys string `json:"jwks_uri"`
	}
	if err := k.get(ctx, k.metadata, &metadata); err != nil {
		return nil, err
	}
	from, err := url.Parse(k.metadata)
	if err != nil {
		return nil, fmt.Errorf("parse the address of Microsoft's metadata: %w", err)
	}
	to, err := url.Parse(metadata.Keys)
	if err != nil || to.Scheme != from.Scheme || to.Host != from.Host {
		return nil, fmt.Errorf("%w: the metadata names keys on another host", errKeys)
	}
	var published struct {
		Keys []struct {
			Type         string   `json:"kty"`
			ID           string   `json:"kid"`
			Modulus      string   `json:"n"`
			Exponent     string   `json:"e"`
			Endorsements []string `json:"endorsements"`
		} `json:"keys"`
	}
	if err := k.get(ctx, metadata.Keys, &published); err != nil {
		return nil, err
	}
	out := map[string]signer{}
	for _, one := range published.Keys {
		if key := public(one.Modulus, one.Exponent); one.Type == "RSA" && one.ID != "" && key != nil {
			out[one.ID] = signer{key: key, endorsements: one.Endorsements}
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: none is published", errKeys)
	}
	return out, nil
}

// minModulus is the shortest key that is trusted, in bits.
const minModulus = 2048

// public is the key of a modulus and an exponent, nil for one that is not
// trusted.
func public(modulus, exponent string) *rsa.PublicKey {
	n, badN := base64.RawURLEncoding.DecodeString(modulus)
	e, badE := base64.RawURLEncoding.DecodeString(exponent)
	if badN != nil || badE != nil || len(e) == 0 || len(e) > 4 {
		return nil
	}
	key := &rsa.PublicKey{N: new(big.Int).SetBytes(n), E: int(new(big.Int).SetBytes(e).Int64())}
	if key.N.BitLen() < minModulus {
		return nil
	}
	return key
}

func (k *keys) get(ctx context.Context, address string, out any) error {
	r, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return fmt.Errorf("make the request for Microsoft's signing keys: %w", err)
	}
	status, _, raw, err := do(k.http, r)
	if err != nil {
		return fmt.Errorf("ask for Microsoft's signing keys: %w", err)
	}
	if status != http.StatusOK {
		return fmt.Errorf("%w: answered HTTP %d", errKeys, status)
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode Microsoft's signing keys: %w", err)
	}
	return nil
}
