package api

import (
	"context"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// ChatSystem is where a chat request comes from, spelled as the type of the
// grants that hold there.
type ChatSystem string

const (
	Slack          ChatSystem = "SLACK"
	MicrosoftTeams ChatSystem = "MICROSOFT_TEAMS"
)

// ChatRequest is one command or button of a person in a chat channel. The
// caller has verified that the chat system sent it to Account's own app:
// nothing here is checked again, and Channel and User are never values a
// button carries.
type ChatRequest struct {
	Account kernel.AccountID
	System  ChatSystem
	At      time.Time
	Command string
	Channel ChatPlace
	// Team is the organization the person belongs to, with an empty ID when it
	// is not stated: a Slack workspace, the connected one for a person who
	// belongs to it, or an Entra tenant.
	Team ChatPlace
	User ChatUser
}

// ChatPlace names a channel, or the workspace or team it is in.
type ChatPlace struct{ ID, Name string }

// ChatUser is what the chat system says of the person; a fact it does not
// give is nil or empty. ID is the Slack member ID or the Entra object ID.
type ChatUser struct {
	ID, DisplayName, RealName, TimeZone string

	Deleted, HasTwoFactor, Admin, Owner, PrimaryOwner *bool
	Restricted, UltraRestricted, Stranger             *bool

	// Team is the ID of the Slack workspace or Entra tenant the person belongs
	// to, empty when the chat system does not state it.
	Team string
	// InTeam is set when the chat system states that the person belongs to the
	// workspace or team the account is connected to. Everybody else is an
	// outsider, also one of whom nothing is stated: a channel can be shared with
	// another company, whose people a grant to the channel is not meant for.
	InTeam bool

	Enterprise *ChatEnterprise
}

// ChatEnterprise is the person's place in a Slack enterprise organization.
type ChatEnterprise struct {
	ID, EnterpriseID, EnterpriseName string
	Admin, Owner                     *bool
	Teams                            []string
}

// ChatAccess is what one chat request may do. The zero value may do nothing.
type ChatAccess struct {
	// Member and Login are the one active managed user holding the person's
	// chat ID; zero without one. They say who acts, whatever decided that the
	// request may.
	Member kernel.MemberID
	Login  string

	may func(Action, kernel.ULID) bool
}

// NewChatAccess is the access that may decides, for each action in a space.
func NewChatAccess(member kernel.MemberID, login string, may func(Action, kernel.ULID) bool) ChatAccess {
	return ChatAccess{Member: member, Login: login, may: may}
}

// May reports whether the request may perform action in space.
func (a ChatAccess) May(action Action, space kernel.ULID) bool {
	return a.may != nil && a.may(action, space)
}

// ChatAuthorizer decides chat requests, each anew: a grant removed before the
// call gives nothing. A refusal is an access that allows nothing, not an
// error, and an error allows nothing either.
type ChatAuthorizer interface {
	AuthorizeChat(ctx context.Context, r ChatRequest) (ChatAccess, error)
}
