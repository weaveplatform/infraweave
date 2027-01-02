package joining

import (
	"cmp"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/connecting"
	"github.com/weaveplatform/infraweave/internal/events/internal/core/port"
	"github.com/weaveplatform/infraweave/internal/kernel"
	"github.com/weaveplatform/infraweave/internal/platform/audit"
	"github.com/weaveplatform/infraweave/internal/platform/internalerror"
	"github.com/weaveplatform/infraweave/internal/platform/outbound"
	"github.com/weaveplatform/infraweave/internal/platform/queue"
)

// codeLife is how long an admin may take to send a code in the team.
const codeLife = 10 * time.Minute

// The command that connects a team, and how a person addresses the bot.
const (
	connect = "connect"
	Mention = "@infraweave"
)

// Code connects one team to the account it was made for. Text is what the
// person sends, which nothing can read again.
type Code struct {
	Text    string
	Expires time.Time
}

// Command is what is sent in the team to connect it.
func (c Code) Command() string { return Mention + " " + connect + " " + c.Text }

func digest(code string) []byte {
	sum := sha256.Sum256([]byte(strings.ToUpper(code)))
	return sum[:]
}

// CreateCode makes a code that connects a team of the installation's bot to p's
// account, once and within ten minutes.
func (s *Service) CreateCode(ctx context.Context, p kernel.Principal) (Code, error) {
	app, err := s.app(ctx, p.AccountID)
	if err != nil {
		return Code{}, err
	}
	if app.Own() {
		return Code{}, ErrOwnApp
	}
	raw := make([]byte, 20)
	_, _ = rand.Read(raw) // never fails
	code, now := Code{Text: base32.StdEncoding.EncodeToString(raw), Expires: s.d.Now().Add(codeLife)}, s.d.Now()
	return code, s.d.Atomic(ctx, func(ctx context.Context) error {
		if err := s.d.Store.PruneCodes(ctx, now); err != nil {
			return err //nolint:wrapcheck // the store names the write
		}
		if err := s.d.Store.SaveCode(ctx, digest(code.Text), p.AccountID, code.Expires); err != nil {
			return err //nolint:wrapcheck // as above
		}
		//nolint:wrapcheck // as above
		return s.d.Store.Audit(ctx, connecting.Entry(p, audit.TeamsConnectCodeCreate, "CREATE", app.ID, app.AppID))
	})
}

// Kind is what happened in a team.
type Kind string

// What Teams tells a bot: it was added to a team or removed from it, the team
// has another name, a channel is new or has another name, a channel is gone,
// and somebody spoke to the bot.
const (
	Added          Kind = "added"
	Removed        Kind = "removed"
	Renamed        Kind = "renamed"
	ChannelSet     Kind = "channel set"
	ChannelDeleted Kind = "channel deleted"
	Said           Kind = "said"
)

// Event is one request of Teams about a team, which Microsoft vouched for.
// Address is where the team's bot API is, User the Entra ID of who caused it,
// and Text what they said to the bot.
type Event struct {
	Kind           Kind
	Team, TeamName string
	Channel        Channel
	Address        string
	User           string
	At             time.Time
	Text           string
}

// What the bot says about a connection.
const (
	howTo = "This team is not connected to infraweave yet. An admin of an infraweave account makes a code for it, " +
		"and then somebody sends `" + Mention + " " + connect + " <code>` here."
	connected = "This team is connected to infraweave."
	already   = "This team is already connected to infraweave."
	badCode   = "This code is not known, was used or has expired. An admin of the infraweave account can make another one."
	ownBot    = "The account of this code has its own bot, which connects this team when it is added to it."
)

// Known reports whether app connects the team id to an account.
func (s *Service) Known(ctx context.Context, app App, id string) (Team, bool, error) {
	return s.d.Store.TeamOf(ctx, app.ID, id) //nolint:wrapcheck // the store names the read
}

// Hear takes e, which came to app, and answers what the bot says to it, "" for
// nothing. An account's own bot connects each team it hears from. The
// installation's needs a code, and until it gets one it keeps nothing and says
// how to connect.
func (s *Service) Hear(ctx context.Context, app App, e Event) (string, error) {
	if e.Kind == Removed {
		return "", s.d.Atomic(ctx, func(ctx context.Context) error {
			return s.d.Store.DisconnectTeam(ctx, app.ID, e.Team, e.At) //nolint:wrapcheck // the store names the write
		})
	}
	code, asks := codeOf(e)
	t, known, err := s.Known(ctx, app, e.Team)
	switch {
	case err != nil:
		return "", err
	case known:
		if err := s.change(ctx, t, e); err != nil || !asks {
			return "", err
		}
		return already, nil
	case app.Own():
		if err := s.join(ctx, app, app.Account, e); err != nil || !asks {
			return "", err
		}
		return already, nil
	case asks && code != "":
		return s.redeem(ctx, app, code, e)
	case e.Kind == Added, e.Kind == Said:
		return howTo, nil
	}
	return "", nil
}

// codeOf is the code that e holds, and whether it asks to connect at all.
func codeOf(e Event) (string, bool) {
	words := strings.Fields(e.Text)
	if e.Kind != Said || len(words) == 0 || !strings.EqualFold(words[0], connect) {
		return "", false
	}
	if len(words) != 2 {
		return "", true
	}
	return words[1], true
}

// change records what e says of the connected team t.
func (s *Service) change(ctx context.Context, t Team, e Event) error {
	moved := e.Address != t.Address
	if !moved && e.Kind == Said {
		return nil
	}
	return s.d.Atomic(ctx, func(ctx context.Context) error {
		if moved {
			t.Address = e.Address
			if err := s.d.Store.MoveTeam(ctx, t); err != nil {
				return err //nolint:wrapcheck // the store names the write
			}
		}
		switch e.Kind {
		case Renamed:
			t.Name = e.TeamName
			return s.d.Store.RenameTeam(ctx, t, e.At) //nolint:wrapcheck // as above
		case ChannelSet:
			return s.d.Store.SetChannel(ctx, t, e.Channel, e.At) //nolint:wrapcheck // as above
		case ChannelDeleted:
			return s.d.Store.DeleteChannel(ctx, t, e.Channel.ID) //nolint:wrapcheck // as above
		case Added:
			// The bot is in one more channel, or in the team anew.
			return s.d.Enqueue(ctx, Key{Account: t.Account, Team: t.ID})
		case Removed, Said:
		}
		return nil
	})
}

// join connects the team of e to account. Its channels are read afterwards:
// what Teams sends names one of them at most.
func (s *Service) join(ctx context.Context, app App, account kernel.AccountID, e Event) error {
	t := Team{Account: account, App: app.ID, ID: e.Team, Name: cmp.Or(e.TeamName, e.Team), Address: e.Address, ConnectedAt: e.At}
	return s.d.Atomic(ctx, func(ctx context.Context) error {
		if err := s.d.Store.ConnectTeam(ctx, t); err != nil {
			return err //nolint:wrapcheck // the store names the write, or ErrTaken
		}
		by := kernel.Principal{Kind: kernel.PrincipalChat, AccountID: account, Source: kernel.SourceTeams, Identity: e.User}
		entry := connecting.Entry(by, audit.TeamsIntegrationConnect, "CREATE", t.ID, t.Name)
		if err := s.d.Store.Audit(ctx, entry); err != nil {
			return err //nolint:wrapcheck // as above
		}
		return s.d.Enqueue(ctx, Key{Account: account, Team: t.ID})
	})
}

var errOldCode = errors.New("the account has a bot of its own")

// redeem connects the team of e to the account that code was made for. A code
// that connects nothing can be used again.
func (s *Service) redeem(ctx context.Context, app App, code string, e Event) (string, error) {
	ok := false
	err := s.d.Atomic(ctx, func(ctx context.Context) error {
		var account kernel.AccountID
		var err error
		if account, ok, err = s.d.Store.TakeCode(ctx, digest(code), s.d.Now()); err != nil || !ok {
			return err //nolint:wrapcheck // the store names the read
		}
		if _, own, err := s.d.Store.OwnApp(ctx, account); err != nil || own {
			return cmp.Or(err, errOldCode) //nolint:wrapcheck // as above
		}
		return s.join(ctx, app, account, e)
	})
	switch {
	case errors.Is(err, errOldCode):
		return ownBot, nil
	case errors.Is(err, ErrTaken):
		return already, nil
	case err != nil:
		return "", err
	case !ok:
		return badCode, nil
	}
	return connected, nil
}

// Reading is the job that reads the name and the channels of a team.
var Reading = queue.Kind{Name: "events.teams.read", Queue: queue.Deliveries, Policy: queue.Ignore}

var errPayload = errors.New("the job names no team")

// Refresh reads the team that the job names from Microsoft.
func (s *Service) Refresh(ctx context.Context, job queue.Job) error {
	var key Key
	if err := json.Unmarshal(job.Payload, &key); err != nil || key.Account.IsZero() || key.Account.ULID != job.Account {
		return queue.Permanent(errPayload) //nolint:wrapcheck // queue control classification
	}
	_, err := s.Read(ctx, key)
	if refusal, ok := errors.AsType[*port.ChatError](err); ok {
		switch {
		case !refusal.Later:
			return queue.Permanent(err) //nolint:wrapcheck // as above
		case refusal.After > 0:
			return queue.Snooze(min(refusal.After, time.Hour)) //nolint:wrapcheck // as above
		}
	}
	return err
}

// Read asks Microsoft for the name and the channels of the team that key names,
// keeps them and answers the channels, none for a team that is no longer
// connected. It holds the team meanwhile, so that a channel that changes while it
// asks is changed after it.
func (s *Service) Read(ctx context.Context, key Key) ([]Channel, error) {
	var channels []Channel
	err := s.d.Atomic(ctx, func(ctx context.Context) error {
		t, ok, err := s.d.Store.HoldTeam(ctx, key)
		if err != nil || !ok {
			return err //nolint:wrapcheck // the store names the read
		}
		app, ok, err := s.Inbound(ctx, t.App)
		if err != nil || !ok {
			return err
		}
		asking := outbound.About(ctx, outbound.Subject{Account: t.Account, Kind: internalerror.TeamsIntegration, ID: t.Account.ULID})
		if t.Name, err = s.d.Microsoft.TeamName(asking, app, t.Address, t.ID); err != nil {
			return fmt.Errorf("read a team from Microsoft: %w", err)
		}
		if channels, err = s.d.Microsoft.Channels(asking, app, t.Address, t.ID); err != nil {
			return fmt.Errorf("read the channels of a team from Microsoft: %w", err)
		}
		return s.d.Store.DescribeTeam(ctx, t, channels) //nolint:wrapcheck // the store names the write
	})
	return channels, err
}
