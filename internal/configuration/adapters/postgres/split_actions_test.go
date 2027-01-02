package postgres_test

import (
	"errors"
	"testing"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	"github.com/weaveplatform/infraweave/internal/configuration/core/contexts"
	"github.com/weaveplatform/infraweave/internal/kernel"
)

// decides checks that err refuses action, or that it is nil when action is
// empty.
func decides(t *testing.T, what string, err error, action accessapi.Action) {
	t.Helper()
	d, ok := errors.AsType[*contexts.Denied](err)
	if action == "" && err != nil || action != "" && (!ok || d.Action != action) {
		t.Errorf("%s = %v, want a refusal of %q", what, err, action)
	}
}

// holding is a caller that holds SPACE_READ and actions in team and app.
func (f *fixture) holding(actions ...accessapi.Action) kernel.Principal {
	p := kernel.Principal{Kind: kernel.PrincipalAPIKey, ActorID: kernel.NewULID(), AccountID: f.acct, Login: "split", Source: "oidc", Identity: "split"}
	held := append([]accessapi.Action{accessapi.ActionSpaceRead}, actions...)
	f.authz[p.Caller()] = map[kernel.ULID][]accessapi.Action{f.sp["team"]: held, f.sp["app"]: held}
	return p
}

// TestAccSplitConfigActions checks that a caller holding one kind's config
// action, of a stack and of a context, writes and deletes elements of that
// kind alone: neither a value a template makes secret, nor a change of an
// element from one kind to the other, passes for it, while the broader
// action admits every one.
func TestAccSplitConfigActions(t *testing.T) {
	ctx := t.Context()
	for _, owner := range []struct {
		name                                           string
		addPlain, addSecret, deletePlain, deleteSecret accessapi.Action
		add, del                                       accessapi.Action
		set                                            func(*fixture, kernel.Principal, contexts.ElementInput) error
		remove                                         func(*fixture, kernel.Principal, string) error
	}{
		{
			name:     "stack",
			addPlain: accessapi.ActionStackAddPlaintextConfig, addSecret: accessapi.ActionStackAddSecretConfig,
			deletePlain: accessapi.ActionStackDeletePlaintextConfig, deleteSecret: accessapi.ActionStackDeleteSecretConfig,
			add: accessapi.ActionStackAddConfig, del: accessapi.ActionStackDeleteConfig,
			set: func(f *fixture, p kernel.Principal, in contexts.ElementInput) error {
				_, _, err := f.svc.SetStackElement(ctx, p, "web", in, "", "/id")
				return err
			},
			remove: func(f *fixture, p kernel.Principal, name string) error {
				_, err := f.svc.DeleteStackElement(ctx, p, "web", name)
				return err
			},
		},
		{
			name:     "context",
			addPlain: accessapi.ActionContextAddPlaintextConfig, addSecret: accessapi.ActionContextAddSecretConfig,
			deletePlain: accessapi.ActionContextDeletePlaintextConfig, deleteSecret: accessapi.ActionContextDeleteSecretConfig,
			add: accessapi.ActionContextUpdate, del: accessapi.ActionContextUpdate,
			set: func(f *fixture, p kernel.Principal, in contexts.ElementInput) error {
				_, _, err := f.svc.SetElement(ctx, p, "shared", in, "", "/id")
				return err
			},
			remove: func(f *fixture, p kernel.Principal, name string) error {
				_, err := f.svc.DeleteElement(ctx, p, "shared", name)
				return err
			},
		},
	} {
		t.Run(owner.name, func(t *testing.T) {
			f := newFixture(t)
			f.create(t, "Shared", "team")
			plain, secret := variable("LEVEL", "info"), contexts.ElementInput{Name: "TOKEN", Value: new("s3cret"), WriteOnly: true}
			adder, sealer := f.holding(owner.addPlain), f.holding(owner.addSecret)
			dropper, shredder := f.holding(owner.deletePlain), f.holding(owner.deleteSecret)
			broad := f.holding(owner.add, owner.del)

			decides(t, "the plaintext adder's secret", owner.set(f, adder, secret), owner.addSecret)
			decides(t, "the secret adder's plaintext", owner.set(f, sealer, plain), owner.addPlain)
			decides(t, "the deleter's plaintext", owner.set(f, dropper, plain), owner.addPlain)
			decides(t, "the plaintext adder's plaintext", owner.set(f, adder, plain), "")
			decides(t, "the secret adder's secret", owner.set(f, sealer, secret), "")

			decides(t, "a template of a secret", owner.set(f, adder, variable("COPY", "${{ env.TOKEN }}")), owner.addSecret)
			decides(t, "a secret made plaintext", owner.set(f, adder, variable("TOKEN", "x")), owner.addSecret)
			decides(t, "a plaintext made secret", owner.set(f, sealer,
				contexts.ElementInput{Name: "LEVEL", Value: new("x"), WriteOnly: true}), owner.addPlain)
			both := f.holding(owner.addPlain, owner.addSecret)
			decides(t, "both kinds' change to secret", owner.set(f, both,
				contexts.ElementInput{Name: "LEVEL", Value: new("x"), WriteOnly: true}), "")
			decides(t, "both kinds' change to plaintext", owner.set(f, both, plain), "")

			decides(t, "the plaintext deleter's secret", owner.remove(f, dropper, "TOKEN"), owner.deleteSecret)
			decides(t, "the secret deleter's plaintext", owner.remove(f, shredder, "LEVEL"), owner.deletePlain)
			decides(t, "the adder's delete", owner.remove(f, adder, "LEVEL"), owner.deletePlain)
			decides(t, "the plaintext deleter's plaintext", owner.remove(f, dropper, "LEVEL"), "")
			decides(t, "the secret deleter's secret", owner.remove(f, shredder, "TOKEN"), "")

			decides(t, "the broad action's plaintext", owner.set(f, broad, plain), "")
			decides(t, "the broad action's secret", owner.set(f, broad, secret), "")
			decides(t, "the broad action's change", owner.set(f, broad, variable("TOKEN", "x")), "")
			decides(t, "the broad action's delete", owner.remove(f, broad, "TOKEN"), "")
		})
	}
}

// TestAccContextCreatePlaintext checks that CONTEXT_CREATE_PLAINTEXT
// creates a context whose elements are all plaintext, stores nothing of
// one that holds a secret, and that CONTEXT_CREATE creates both.
func TestAccContextCreatePlaintext(t *testing.T) {
	ctx := t.Context()
	f := newFixture(t)
	create := func(p kernel.Principal, name string, config ...contexts.ElementInput) error {
		_, err := f.svc.Create(ctx, p, contexts.Input{Name: name, Space: "team", Config: config})
		return err
	}
	secret := contexts.ElementInput{Name: "TOKEN", Value: new("s3cret"), WriteOnly: true}
	split, broad := f.holding(accessapi.ActionContextCreatePlaintext), f.holding(accessapi.ActionContextCreate)
	decides(t, "an empty context", create(split, "Empty"), "")
	decides(t, "a plaintext context", create(split, "Plain", variable("A", "1")), "")
	decides(t, "a secret context", create(split, "Secret", variable("A", "1"), secret), accessapi.ActionContextCreate)
	if _, err := f.svc.Context(ctx, f.acct, "secret"); !errors.Is(err, contexts.ErrNotFound) {
		t.Errorf("the refused context reads %v", err)
	}
	decides(t, "the broad action's secret context", create(broad, "Secret", secret), "")
}
