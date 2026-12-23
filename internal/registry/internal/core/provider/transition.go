package provider

import (
	"errors"
	"fmt"
)

// Status is a provider version's place in its lifecycle, as the API
// names it.
type Status string

// The statuses of a provider version. A new version is a Draft.
const (
	Draft     Status = "DRAFT"
	Published Status = "PUBLISHED"
	Revoked   Status = "REVOKED"
)

// Event is a write that moves a provider version between statuses.
type Event int

// The events of a provider version's lifecycle. Creating a version is no
// event: it starts as Draft.
const (
	Publish Event = iota
	Revoke
	Delete
)

func (e Event) String() string {
	switch e {
	case Publish:
		return "publish"
	case Revoke:
		return "revoke"
	default:
		return "delete"
	}
}

// ErrInvalidState refuses an event the version's status does not take.
var ErrInvalidState = errors.New("the provider version's status does not allow this")

// move is one row of the lifecycle: the status an event leads to, or
// that it deletes the version.
type move struct {
	to      Status
	deleted bool
}

// lifecycle is every event each status takes. A deleted draft's number
// is free again; a revoked version stays and its number is never reused.
// Every pair it lacks is refused.
//
// ref: Spacelift's request docs, "Publish an existing Terraform provider version.",
// "Delete a draft Terraform provider version.", "Revoke a published Terraform provider version."
// ref: report 15 § 10.2; decision 0014 § "Provider versions"; C136
var lifecycle = map[Status]map[Event]move{
	Draft:     {Publish: {to: Published}, Delete: {deleted: true}},
	Published: {Revoke: {to: Revoked}},
}

// Transition is the status event e moves a version in status from to,
// or deleted when e deletes it; ErrInvalidState when from does not take
// e.
func Transition(from Status, e Event) (to Status, deleted bool, err error) {
	m, ok := lifecycle[from][e]
	if !ok {
		return "", false, fmt.Errorf("%w: a %s version cannot %s", ErrInvalidState, from, e)
	}
	return m.to, m.deleted, nil
}
