package model

import (
	"encoding/json"
	"time"

	"github.com/weaveplatform/infraweave/internal/kernel"
)

// Mode is a lock's mode, as state_locks.mode holds it.
type Mode string

const (
	// Shared is the lock of a run that reads the state, which other
	// shared holders hold too.
	Shared Mode = "shared"
	// Exclusive is the lock of a run that writes the state, which no
	// other lock is held beside.
	Exclusive Mode = "exclusive"
)

// MaxLockInfo is the largest LockInfo in bytes; it matches the CHECK on
// state_locks.info in the postgres adapter's migration.
const MaxLockInfo = 16 << 10

// Lock is a lock held on a workspace: ID is its LockInfo's ID, Run the
// run that took it, TriggeredBy the login or trigger that created that
// run, which the workspace's lockedBy answers, and Info the LockInfo as
// the client sent it, which a conflict answers.
type Lock struct {
	ID          string
	Mode        Mode
	Run         kernel.ULID
	TriggeredBy string
	Info        json.RawMessage
	CreatedAt   time.Time
}

// Holder is the lock a conflict over held names: the exclusive lock when
// one is held, which no other lock is held beside, else the oldest.
func Holder(held []Lock) Lock {
	for _, l := range held {
		if l.Mode == Exclusive {
			return l
		}
	}
	return held[0]
}
