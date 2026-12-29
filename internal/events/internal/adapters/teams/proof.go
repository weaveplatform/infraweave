package teams

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"fmt"

	"github.com/weaveplatform/infraweave/internal/events/internal/core/runmessage"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// purpose is what the key of the buttons' proofs is derived for.
//
// ref: decision 0013 § "Derived keys"
const purpose = "teams-button"

// Keys derive the key of the buttons' proofs; crypt.Keyring is one. DerivedKey
// takes the ID of the data key that a proof names, so that a button still works
// after a rotation, until that key is destroyed.
type Keys interface {
	DeriveKey(purpose string) ([]byte, uint32, error)
	DerivedKey(purpose string, id uint32) ([]byte, error)
}

// data is what a pressed button sends back. Teams sends it as the card has it,
// and anybody can post a card in which the bot is named, so Proof shows that
// Run is the one that the button was made for. It says nothing of who may press.
type data struct {
	Run   string `json:"run"`
	Proof string `json:"proof"`
}

// proved is the data of the buttons for account's run: the ID of the data key
// and the HMAC-SHA-256 of the account and the run, in base64url.
func (c *Chat) proved(account kernel.AccountID, run kernel.ULID) (*data, error) {
	key, id, err := c.keys.DeriveKey(purpose)
	if err != nil {
		return nil, fmt.Errorf("derive the key of a button for Teams: %w", err)
	}
	proof := append(binary.BigEndian.AppendUint32(nil, id), sum(key, account, run)...)
	return &data{Run: run.String(), Proof: base64.RawURLEncoding.EncodeToString(proof)}, nil
}

func sum(key []byte, account kernel.AccountID, run kernel.ULID) []byte {
	h := hmac.New(sha256.New, key)
	h.Write(account.ULID[:])
	h.Write(run[:])
	return h.Sum(nil)
}

// Genuine reports whether proof was made for a button of account's run.
func (c *Chat) Genuine(account kernel.AccountID, run kernel.ULID, proof string) bool {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(proof)
	if err != nil || len(raw) != 4+sha256.Size {
		return false
	}
	key, err := c.keys.DerivedKey(purpose, binary.BigEndian.Uint32(raw))
	return err == nil && hmac.Equal(raw[4:], sum(key, account, run))
}

// buttons are m's, each with what it sends back.
func (c *Chat) buttons(account kernel.AccountID, m runmessage.Message) ([]action, error) {
	all := m.Buttons()
	if len(all) == 0 {
		return nil, nil
	}
	with, err := c.proved(account, m.Run)
	if err != nil {
		return nil, err
	}
	out := make([]action, len(all))
	for i, b := range all {
		out[i] = action{Type: "Action.Execute", Title: b.Label, Verb: b.Action, Style: styles[b.Action], Data: with}
	}
	return out, nil
}
