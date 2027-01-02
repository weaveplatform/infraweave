package registry

import (
	"bytes"
	"context"
	"crypto/fips140"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/internal/platform/testkit/repofiles"
	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// gpgFixtures are the public keys GnuPG made for the registry's key
// tests, each beside the listing gpg --show-keys printed for it.
const gpgFixtures = "internal/registry/core/gpg/testdata/"

// gpgKeySteps keep armour a scenario cannot write inline, as a JSON
// string's content under a name its bodies resolve, and read the GPG key
// view's members that a scenario cannot state as a literal.
type gpgKeySteps struct{ w *harness.World }

func (s *gpgKeySteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^the GPG key fixture "([a-z-]+)" is kept as "(\w+)"$`, s.fixture)
	sc.Step(`^a generated (private|public) key block is kept as "(\w+)"$`, s.generated)
	sc.Step(`^the answer lists the (?:GPG keys|Terraform providers) "([^"]*)"$`, s.lists)
	sc.Step(`^the answer's createdAt and updatedAt are one Unix second of the last minute$`, s.created)
	sc.Step(`^the answer has no member "(\w+)"$`, s.absent)
	sc.Step(`^the problem refuses the field "([^"]+)" saying "([^"]+)"$`, s.saying)
	sc.Step(`^the problem refuses the field "([^"]+)" saying '([^']+)'$`, s.saying)
	sc.Step(`^the answer's (createdAt|updatedAt|revokedAt) is kept as "(\w+)"$`, s.keepTime)
	sc.Step(`^the answer's (createdAt|updatedAt|revokedAt) is (later than|equal to) the one kept as "(\w+)"$`,
		s.compareTime)
	sc.Step(`^the clock passes the second kept as "(\w+)"$`, s.passes)
	sc.Step(`^the answer's (\w+) holds exactly "([^"]*)"$`, s.holdsExactly)
}

// holdsExactly checks that the last answer's member is a list of the
// strings want names, comma-separated, in any order.
func (s *gpgKeySteps) holdsExactly(member, want string) error {
	var body map[string]json.RawMessage
	var got []string
	r := s.w.Last()
	if json.Unmarshal(r.Body, &body) != nil || json.Unmarshal(body[member], &got) != nil {
		return fmt.Errorf("%w: no list %s in %d %s", harness.ErrStep, member, r.Status, r.Body)
	}
	exp := s.w.SlugList(want)
	slices.Sort(got)
	slices.Sort(exp)
	if !slices.Equal(got, exp) {
		return fmt.Errorf("%w: %s holds %q, want %q", harness.ErrStep, member, got, exp)
	}
	return nil
}

// passes waits until the wall clock's Unix second is past the one kept
// as kept, so a write after it is stamped later in the API's whole
// seconds.
func (s *gpgKeySteps) passes(ctx context.Context, kept string) error {
	second, err := strconv.ParseInt(s.w.IDs[kept], 10, 64)
	if err != nil {
		return fmt.Errorf("%w: no time kept as %q", harness.ErrStep, kept)
	}
	tick := time.NewTicker(50 * time.Millisecond)
	defer tick.Stop()
	for time.Now().Unix() <= second {
		select {
		case <-ctx.Done():
			return ctx.Err() //nolint:wrapcheck // the scenario's end
		case <-tick.C:
		}
	}
	return nil
}

// seconds reads the last answer's member name, Unix seconds.
func (s *gpgKeySteps) seconds(name string) (int64, error) {
	var members map[string]json.RawMessage
	r := s.w.Last()
	if err := json.Unmarshal(r.Body, &members); err != nil {
		return 0, fmt.Errorf("%w: not an object: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	var t int64
	if err := json.Unmarshal(members[name], &t); err != nil {
		return 0, fmt.Errorf("%w: no %s in %d %s", harness.ErrStep, name, r.Status, r.Body)
	}
	return t, nil
}

// keepTime keeps the last answer's time member under as.
func (s *gpgKeySteps) keepTime(name, as string) error {
	t, err := s.seconds(name)
	if err != nil {
		return err
	}
	s.w.IDs[as] = fmt.Sprint(t)
	return nil
}

// compareTime checks the last answer's time member against the one
// kept as kept.
func (s *gpgKeySteps) compareTime(name, how, kept string) error {
	t, err := s.seconds(name)
	if err != nil {
		return err
	}
	want, err := strconv.ParseInt(s.w.IDs[kept], 10, 64)
	if err != nil {
		return fmt.Errorf("%w: no time kept as %q", harness.ErrStep, kept)
	}
	if (how == "equal to" && t != want) || (how == "later than" && t <= want) {
		return fmt.Errorf("%w: %s is %d, want %s %d", harness.ErrStep, name, t, how, want)
	}
	return nil
}

// saying checks that the last answer, a problem, refuses the field at
// pointer with message, the words Spacelift answers for the refusal.
func (s *gpgKeySteps) saying(pointer, message string) error {
	var p struct {
		Errors []struct {
			Pointer string `json:"pointer"`
			Message string `json:"message"`
		} `json:"errors"`
	}
	r := s.w.Last()
	if json.Unmarshal(r.Body, &p) == nil {
		for _, e := range p.Errors {
			if e.Pointer == pointer && e.Message == message {
				return nil
			}
		}
	}
	return fmt.Errorf("%w: no error at %s saying %q: %d %s", harness.ErrStep, pointer, message, r.Status, r.Body)
}

// absent checks that the last answer, a JSON object of any status, has
// no member name.
func (s *gpgKeySteps) absent(name string) error {
	var members map[string]json.RawMessage
	r := s.w.Last()
	if err := json.Unmarshal(r.Body, &members); err != nil {
		return fmt.Errorf("%w: not an object: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	if _, ok := members[name]; ok {
		return fmt.Errorf("%w: the answer has %q: %d %s", harness.ErrStep, name, r.Status, r.Body)
	}
	return nil
}

// keep keeps text under name as a JSON string's content, so a body
// '{"asciiArmor":"{name}"}' carries it.
func (s *gpgKeySteps) keep(name, text string) error {
	b, err := json.Marshal(text)
	if err != nil {
		return fmt.Errorf("%w: %w", harness.ErrStep, err)
	}
	s.w.IDs[name] = string(b[1 : len(b)-1])
	return nil
}

// fixture keeps the armour of the fixture file.asc under name.
func (s *gpgKeySteps) fixture(file, name string) error {
	b, err := repofiles.Read(s.w.Suite.T, gpgFixtures+file+".asc")
	if err != nil {
		return fmt.Errorf("%w: the fixture %s: %w", harness.ErrStep, file, err)
	}
	return s.keep(name, string(b))
}

// generated keeps under name the private or public block of a key
// generated now. The key is generated with FIPS 140-3 enforcement
// lifted, since a version 4 key's fingerprint is its SHA-1 and the
// acceptance binary may run with fips140=only.
func (s *gpgKeySteps) generated(kind, name string) error {
	var (
		e   *openpgp.Entity
		err error
	)
	fips140.WithoutEnforcement(func() {
		e, err = openpgp.NewEntity("Generated", "", "", &packet.Config{
			Algorithm: packet.PubKeyAlgoRSA, RSABits: 2048,
		})
	})
	if err != nil {
		return fmt.Errorf("%w: generate a key: %w", harness.ErrStep, err)
	}
	block, write := openpgp.PublicKeyType, e.Serialize
	if kind == "private" {
		block, write = openpgp.PrivateKeyType, func(w io.Writer) error { return e.SerializePrivate(w, nil) }
	}
	var b bytes.Buffer
	w, err := armor.Encode(&b, block, nil)
	if err == nil {
		err = write(w)
	}
	if err == nil {
		err = w.Close()
	}
	if err != nil {
		return fmt.Errorf("%w: armour a %s key: %w", harness.ErrStep, kind, err)
	}
	return s.keep(name, b.String())
}

// lists checks that the last answer is a page of the GPG keys or
// Terraform providers want names by ID, comma-separated, in order.
func (s *gpgKeySteps) lists(want string) error {
	var page struct {
		Items []struct {
			ID string `json:"id"`
		} `json:"items"`
	}
	r := s.w.Last()
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &page) != nil {
		return fmt.Errorf("%w: not a page: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	got := []string{}
	for _, it := range page.Items {
		got = append(got, it.ID)
	}
	if exp := s.w.SlugList(want); !slices.Equal(got, exp) {
		return fmt.Errorf("%w: the page lists %q, want %q", harness.ErrStep, got, exp)
	}
	return nil
}

// created checks that the last answer's createdAt and updatedAt are one
// value, Unix seconds within the last minute.
func (s *gpgKeySteps) created() error {
	var k struct {
		CreatedAt int64 `json:"createdAt"`
		UpdatedAt int64 `json:"updatedAt"`
	}
	r := s.w.Last()
	if err := json.Unmarshal(r.Body, &k); err != nil {
		return fmt.Errorf("%w: not a key: %s", harness.ErrStep, r.Body)
	}
	now := time.Now().Unix()
	if k.CreatedAt != k.UpdatedAt || k.CreatedAt > now+1 || k.CreatedAt < now-60 {
		return fmt.Errorf("%w: createdAt %d and updatedAt %d, want one Unix second near %d",
			harness.ErrStep, k.CreatedAt, k.UpdatedAt, now)
	}
	return nil
}
