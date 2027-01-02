package chatting

import (
	"context"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Pressed is what a button did. Without a text in Answer it did what it says,
// so the person may see Run, which is Account's.
type Pressed struct {
	Answer  Answer
	Account kernel.AccountID
	Run     kernel.ULID
}

// prompt is how long a press is worked on while the person waits for its
// answer. Teams gives up a few seconds later.
const prompt = 5 * time.Second

const working = "infraweave is still working on this."

// Press does what the button r asks for and answers it, for a chat system that
// takes the answer of a button in the response to its request. What it can't do
// at once a job does.
func (s *Service) Press(ctx context.Context, app, digest string, r Request) (Pressed, error) {
	account, ok, err := s.d.Store.Account(ctx, app, r.Chat.Team.ID)
	if err != nil {
		return Pressed{}, err //nolint:wrapcheck // the store names the read
	}
	if !ok {
		return Pressed{Answer: *s.unknown()}, nil
	}
	r.Chat.Account, r.Chat.At = account, s.d.Now()
	key := Key{Account: account, Digest: digest}
	if err := s.d.Atomic(ctx, func(ctx context.Context) error {
		_, err := s.d.Store.KeepRequest(ctx, key, r, s.d.Now())
		return err //nolint:wrapcheck // as above
	}); err != nil {
		return Pressed{}, err
	}
	a, err := s.now(ctx, key, r)
	if err != nil {
		s.d.Log.WarnContext(ctx, "a button was not acted on at once", "account", account, "verb", r.Verb, "error", err)
		ctx := context.WithoutCancel(ctx)
		return Pressed{Answer: Answer{Text: working}}, s.d.Atomic(ctx, func(ctx context.Context) error { return s.d.Enqueue(ctx, key) })
	}
	// A run that names none was answered with a text.
	run, _ := kernel.ParseULID(r.Subject) //nolint:errcheck // as above
	return Pressed{Answer: *a, Account: account, Run: run}, nil
}

func (s *Service) now(ctx context.Context, key Key, r Request) (*Answer, error) {
	ctx, cancel := context.WithTimeout(ctx, prompt)
	defer cancel()
	return s.act(ctx, key, r)
}
