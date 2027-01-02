package filetoken_test

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/weaveplatform/infraweave/internal/platform/objectstore"
	"github.com/weaveplatform/infraweave/internal/registry/adapters/protocol/filetoken"
)

// keys derive purpose's key from the data key id names, of which active
// is the one DeriveKey uses; a key not in data is unknown.
type keys struct {
	active uint32
	data   map[uint32]string
	fail   error
}

func (k *keys) DeriveKey(purpose string) ([]byte, uint32, error) {
	if k.fail != nil {
		return nil, 0, k.fail
	}
	d, err := k.DerivedKey(purpose, k.active)
	return d, k.active, err
}

func (k *keys) DerivedKey(purpose string, id uint32) ([]byte, error) {
	d, ok := k.data[id]
	if !ok {
		return nil, errors.New("unknown data key")
	}
	return []byte(d + "/" + purpose), nil
}

// asPurpose derives every key for purpose, whatever the caller asks.
type asPurpose struct {
	*keys
	purpose string
}

func (a asPurpose) DeriveKey(string) ([]byte, uint32, error) { return a.keys.DeriveKey(a.purpose) }

func TestUnitRegistryFileToken(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	k := &keys{active: 1, data: map[uint32]string{1: "one"}}
	expires := now.Add(time.Minute)
	token, err := filetoken.SealFile(k, objectstore.Modules, "a/b/c", expires)
	if err != nil {
		t.Fatal(err)
	}

	t.Run("opens unchanged before its expiry", func(t *testing.T) {
		f, err := filetoken.OpenFile(k, now, token)
		if err != nil || f.Store != objectstore.Modules || f.Key != "a/b/c" || !f.Expires.Equal(expires) {
			t.Errorf("OpenFile = %+v, %v", f, err)
		}
	})
	t.Run("is refused at its expiry and after it", func(t *testing.T) {
		for _, at := range []time.Time{expires, expires.Add(time.Second)} {
			if _, err := filetoken.OpenFile(k, at, token); !errors.Is(err, filetoken.ErrToken) {
				t.Errorf("OpenFile at %s = %v", at, err)
			}
		}
	})
	t.Run("is refused with any one character changed", func(t *testing.T) {
		const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"
		for i := range token {
			c := string(alphabet[(strings.IndexByte(alphabet, token[i])+1)%len(alphabet)])
			if _, err := filetoken.OpenFile(k, now, token[:i]+c+token[i+1:]); !errors.Is(err, filetoken.ErrToken) {
				t.Errorf("OpenFile with character %d changed = %v", i, err)
			}
		}
	})
	t.Run("is refused when sealed under another purpose's key", func(t *testing.T) {
		other, err := filetoken.SealFile(asPurpose{k, "state-download-url"}, objectstore.Modules, "a/b/c", expires)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := filetoken.OpenFile(k, now, other); !errors.Is(err, filetoken.ErrToken) {
			t.Errorf("OpenFile = %v", err)
		}
	})
	t.Run("is refused in padded or non-URL base64", func(t *testing.T) {
		for name, bad := range map[string]string{
			"padded":  token + strings.Repeat("=", (4-len(token)%4)%4+4),
			"std":     strings.NewReplacer("-", "+", "_", "/").Replace(token) + "+/",
			"empty":   "",
			"garbage": "!!",
			"short":   token[:10],
		} {
			if _, err := filetoken.OpenFile(k, now, bad); !errors.Is(err, filetoken.ErrToken) {
				t.Errorf("a %s token = %v", name, err)
			}
		}
	})
	t.Run("verifies after a rotation until its key is removed", func(t *testing.T) {
		k.active, k.data[2] = 2, "two"
		if _, err := filetoken.OpenFile(k, now, token); err != nil {
			t.Errorf("a token sealed before a rotation = %v", err)
		}
		delete(k.data, 1)
		if _, err := filetoken.OpenFile(k, now, token); !errors.Is(err, filetoken.ErrToken) {
			t.Errorf("a token of a removed data key = %v", err)
		}
	})
	t.Run("is not sealed without a key or for a name too long to frame", func(t *testing.T) {
		if _, err := filetoken.SealFile(&keys{fail: errors.New("sealed")}, objectstore.Modules, "k", expires); err == nil {
			t.Error("a keyring that fails sealed a token")
		}
		long := strings.Repeat("k", 1<<16)
		if _, err := filetoken.SealFile(&keys{active: 1, data: map[uint32]string{1: "one"}}, objectstore.Modules, long, expires); !errors.Is(err, filetoken.ErrToken) {
			t.Errorf("a 64 KiB key = %v", err)
		}
	})
}
