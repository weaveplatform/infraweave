package integration

import (
	"bytes"
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	accessapi "github.com/weaveplatform/infraweave/internal/access/api"
	cloudapi "github.com/weaveplatform/infraweave/internal/cloud/api"
	"github.com/weaveplatform/infraweave/internal/kernel"
	stacksapi "github.com/weaveplatform/infraweave/internal/stacks/api"
)

// Tree is an account's space tree by space ID.
type Tree map[kernel.ULID]accessapi.SpaceNode

func index(nodes []accessapi.SpaceNode) Tree {
	t := make(Tree, len(nodes))
	for _, n := range nodes {
		t[n.ID] = n
	}
	return t
}

// Reach is the spaces whose integrations a stack in space may attach:
// space, then each ancestor reached through an unbroken chain of spaces
// that inherit their parent's entities, nearest first.
//
// ref: decision 0007 § "Evaluation"
func Reach(t Tree, space kernel.ULID) []kernel.ULID {
	out := []kernel.ULID{space}
	for x := t[space]; x.Inherit && !x.Parent.IsZero(); x = t[x.Parent] {
		out = append(out, x.Parent)
	}
	return out
}

// Reached are the spaces of t whose stacks reach space: space itself and
// each space below it whose chain up to space inherits at every step.
func Reached(t Tree, space kernel.ULID) []kernel.ULID {
	var out []kernel.ULID
	for id := range t {
		if slices.Contains(Reach(t, id), space) {
			out = append(out, id)
		}
	}
	slices.SortFunc(out, byID)
	return out
}

func byID(a, b kernel.ULID) int { return bytes.Compare(a[:], b[:]) }

// SpaceGuard is the domain's say in the access domain's space deletes,
// moves and changes of inheritance.
type SpaceGuard struct{ s *Service }

// StackGuard is the domain's say in the stacks domain's stack deletes and
// moves.
type StackGuard struct{ s *Service }

var (
	_ accessapi.SpaceGuard       = SpaceGuard{}
	_ accessapi.SpaceChangeGuard = SpaceGuard{}
	_ stacksapi.StackGuard       = StackGuard{}
)

// SpaceGuard is the service as an accessapi.SpaceGuard.
func (s *Service) SpaceGuard() SpaceGuard { return SpaceGuard{s} }

// StackGuard is the service as a stacksapi.StackGuard.
func (s *Service) StackGuard() StackGuard { return StackGuard{s} }

// SpaceEntities implements accessapi.SpaceEntities.
func (SpaceGuard) SpaceEntities() string { return "AWS or Azure integrations" }

// SpaceInUse reports whether an AWS or an Azure integration lives in
// space, which refuses its deletion.
func (g SpaceGuard) SpaceInUse(ctx context.Context, acct kernel.AccountID, space kernel.ULID) (bool, error) {
	in, err := g.s.store.InSpace(ctx, acct, space)
	if err != nil || in {
		return in, err //nolint:wrapcheck // the store names the read
	}
	return g.s.azure.InSpace(ctx, acct, space) //nolint:wrapcheck // as above
}

// LostOnMove lists each stored attachment m would cut off, of a stack or
// of a module, as "aws integration <name>" or "azure integration <name>".
// A move changes the ancestors of the spaces it moves alone, so only a
// stack or a module in one of them can lose an integration. A legacy
// integration is bound to its stack, not reached through its space.
func (g SpaceGuard) LostOnMove(ctx context.Context, m accessapi.SpaceMove) ([]accessapi.LostReach, error) {
	moved := append([]kernel.ULID{m.Space}, m.Subtree...)
	return g.s.reachLost(ctx, m.Account, func(space kernel.ULID) bool { return slices.Contains(moved, space) },
		func(after Tree) {
			if n, ok := after[m.Space]; ok && len(m.To) > 0 {
				n.Parent = m.To[0]
				after[m.Space] = n
			}
		})
}

// SpaceChanging refuses a change of a space's inheritance that would cut
// a stack or a module off from an integration stored as attached to it,
// naming each as "stack <slug> would no longer reach aws integration
// <name>", or "module <slug>", joined by "; ", in a *kernel.Invalid, as
// the policies domain's guard refuses one. A change that keeps the
// space's inheritance is a move alone, which LostOnMove decides; one
// that changes both is decided here, on the tree with both applied. An
// automatic attachment follows the change instead.
//
// ref: internal/policies/core/policy/guards.go:22 SpaceChanging, its refusal at :67
func (g SpaceGuard) SpaceChanging(ctx context.Context, ch accessapi.SpaceChange) error {
	nodes, err := g.s.spaces.Tree(ctx, ch.Account)
	if err != nil {
		return err //nolint:wrapcheck // the access domain names the read
	}
	if n, ok := index(nodes)[ch.Space]; !ok || n.Inherit == ch.Inherit {
		return nil
	}
	lost, err := g.s.reachLost(ctx, ch.Account, func(kernel.ULID) bool { return true }, func(after Tree) {
		n := after[ch.Space]
		n.Parent, n.Inherit = ch.Parent, ch.Inherit
		after[ch.Space] = n
	})
	if err != nil || len(lost) == 0 {
		return err
	}
	reasons := make([]string, len(lost))
	for n, l := range lost {
		kind := "stack"
		if l.Module {
			kind = "module"
		}
		reasons[n] = fmt.Sprintf("%s %s would no longer reach %s", kind, l.Stack, l.Entity)
	}
	return &kernel.Invalid{Detail: strings.Join(reasons, "; ")}
}

// reachLost lists each integration stored as attached to a stack or a
// module whose space in admits that the account's tree, changed by
// change, would no longer reach, sorted by the stack's or the module's
// slug and then the entity.
func (s *Service) reachLost(ctx context.Context, acct kernel.AccountID, in func(space kernel.ULID) bool, change func(after Tree)) ([]accessapi.LostReach, error) {
	aws, err := s.store.AttachedStacks(ctx, acct)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	azure, err := s.azure.AttachedStacks(ctx, acct)
	if err != nil {
		return nil, err //nolint:wrapcheck // the store names the read
	}
	var stored []cloudapi.ModuleStoredAttachment
	if s.modules != nil {
		if stored, err = s.modules.Stored(ctx, acct); err != nil {
			return nil, err //nolint:wrapcheck // the registry names the read
		}
	}
	if len(aws)+len(azure)+len(stored) == 0 {
		return nil, nil
	}
	stacks, err := s.stacks.ByIDs(ctx, acct, append(aws, azure...))
	if err != nil {
		return nil, err //nolint:wrapcheck // the stacks domain names the read
	}
	homes := map[kernel.ULID]stacksapi.Stack{}
	for id, st := range stacks {
		if in(st.Space) {
			homes[id] = st
		}
	}
	modules := map[kernel.ULID]stacksapi.Stack{}
	for _, a := range stored {
		if in(a.Module.Space) {
			modules[a.Module.ID] = moduleStack(acct, a.Module)
		}
	}
	if len(homes)+len(modules) == 0 {
		return nil, nil
	}
	nodes, err := s.spaces.Tree(ctx, acct)
	if err != nil {
		return nil, err //nolint:wrapcheck // the access domain names the read
	}
	before := index(nodes)
	after := maps.Clone(before)
	change(after)
	var lost []accessapi.LostReach
	for _, set := range []struct {
		homes  map[kernel.ULID]stacksapi.Stack
		module bool
	}{{homes, false}, {modules, true}} {
		if len(set.homes) == 0 {
			continue
		}
		err := s.lost(ctx, acct, slices.Collect(maps.Keys(set.homes)), set.module, func(id, space kernel.ULID) bool {
			home := set.homes[id].Space
			return slices.Contains(Reach(before, home), space) && !slices.Contains(Reach(after, home), space)
		}, func(id kernel.ULID, entity string) {
			lost = append(lost, accessapi.LostReach{Stack: set.homes[id].Slug, Entity: entity, Module: set.module})
		})
		if err != nil {
			return nil, err
		}
	}
	slices.SortFunc(lost, func(a, b accessapi.LostReach) int {
		return cmp.Or(strings.Compare(a.Stack, b.Stack), strings.Compare(a.Entity, b.Entity))
	})
	return lost, nil
}

// held is an integration an attachment holds, as a guard reads it: its
// space, and the entity a refusal names it as.
type held struct {
	space  kernel.ULID
	entity string
}

// lost calls each with every AWS and Azure integration stored as attached
// to one of stacks, or of the modules of those IDs when module is set,
// legacy ones left out, whose space cut, given the stack and the
// integration's space, reports the stack cut off from, named as a guard's
// refusal names it.
func (s *Service) lost(
	ctx context.Context,
	acct kernel.AccountID,
	stacks []kernel.ULID,
	module bool,
	cut func(stack, space kernel.ULID) bool,
	each func(stack kernel.ULID, entity string),
) error {
	aws := func(ctx context.Context, ids []kernel.ULID) (map[kernel.ULID]held, error) {
		all, err := s.store.ByIDs(ctx, acct, ids)
		out := map[kernel.ULID]held{}
		for id, i := range all {
			if !i.Legacy {
				out[id] = held{i.Space, "aws integration " + i.Name}
			}
		}
		return out, err //nolint:wrapcheck // the store names the read
	}
	azure := func(ctx context.Context, ids []kernel.ULID) (map[kernel.ULID]held, error) {
		all, err := s.azure.ByIDs(ctx, acct, ids)
		out := map[kernel.ULID]held{}
		for id, i := range all {
			out[id] = held{i.Space, "azure integration " + i.Name}
		}
		return out, err //nolint:wrapcheck // the store names the read
	}
	for _, k := range []struct {
		kind
		held func(ctx context.Context, ids []kernel.ULID) (map[kernel.ULID]held, error)
	}{{s.aws(), aws}, {s.azureKind(), azure}} {
		attached, err := k.storedOn(ctx, acct, stacks, module)
		if err != nil {
			return err
		}
		var ids []kernel.ULID
		for _, as := range attached {
			for _, a := range as {
				ids = append(ids, a.Integration)
			}
		}
		integrations, err := k.held(ctx, ids)
		if err != nil {
			return err
		}
		for stack, as := range attached {
			for _, a := range as {
				if i, ok := integrations[a.Integration]; ok && cut(stack, i.space) {
					each(stack, i.entity)
				}
			}
		}
	}
	return nil
}

// LostOnMove names each integration stored as attached to the stack that
// m would leave outside its reach, as "aws integration <name>" or "azure
// integration <name>", in order. An automatic attachment follows the
// move instead.
func (g StackGuard) LostOnMove(ctx context.Context, m stacksapi.StackMove) ([]string, error) {
	s := g.s
	nodes, err := s.spaces.Tree(ctx, m.Account)
	if err != nil {
		return nil, err //nolint:wrapcheck // the access domain names the read
	}
	return s.lostOn(ctx, m.Account, m.ID, false, index(nodes), m.To)
}

// lostOn names each integration stored as attached to acct's stack id,
// or its module id when module is set, that the space to of t would not
// reach, in order.
func (s *Service) lostOn(ctx context.Context, acct kernel.AccountID, id kernel.ULID, module bool, t Tree, to kernel.ULID) ([]string, error) {
	reach := Reach(t, to)
	var lost []string
	err := s.lost(ctx, acct, []kernel.ULID{id}, module, func(_, space kernel.ULID) bool {
		return !slices.Contains(reach, space)
	}, func(_ kernel.ULID, entity string) {
		lost = append(lost, entity)
	})
	slices.Sort(lost)
	return lost, err
}

// ModuleGuard is the domain's say in the registry's module moves.
type ModuleGuard struct{ s *Service }

var _ cloudapi.ModuleGuard = ModuleGuard{}

// ModuleGuard is the service as a cloudapi.ModuleGuard.
func (s *Service) ModuleGuard() ModuleGuard { return ModuleGuard{s} }

// LostOnMove names each integration stored as attached to acct's module
// that the space to would not reach, as "aws integration <name>" or
// "azure integration <name>", in order. An automatic attachment follows
// the move instead.
func (g ModuleGuard) LostOnMove(ctx context.Context, acct kernel.AccountID, module, to kernel.ULID) ([]string, error) {
	nodes, err := g.s.spaces.Tree(ctx, acct)
	if err != nil {
		return nil, err //nolint:wrapcheck // the access domain names the read
	}
	return g.s.lostOn(ctx, acct, module, true, index(nodes), to)
}

// Deleting deletes the stack's AWS and Azure attachments, its legacy AWS
// integration and its Google Cloud integration with the service account
// the installation created for it, which mean nothing without it.
func (g StackGuard) Deleting(ctx context.Context, st stacksapi.Stack) error {
	if err := g.s.store.DeleteStack(ctx, st.Account, st.ID); err != nil {
		return err //nolint:wrapcheck // the store names the write
	}
	if err := g.s.azure.DeleteStack(ctx, st.Account, st.ID); err != nil {
		return err //nolint:wrapcheck // as above
	}
	return g.s.deleteStackGCP(ctx, st)
}

// integrationMove refuses moving i to space when a stack i is stored as
// attached to could no longer reach it, naming each stack. i's row is
// locked FOR UPDATE, so no attachment is made meanwhile.
func (s *Service) integrationMove(ctx context.Context, i Integration, space kernel.ULID) error {
	if i.Legacy {
		return nil
	}
	return s.moveFrom(ctx, s.aws(), i.Account, i.ID, i.Name, space)
}

// moveFrom refuses moving acct's integration id of the kind k, named
// name, to space when a stack it is stored as attached to could no longer
// reach it, naming each stack.
func (s *Service) moveFrom(ctx context.Context, k kind, acct kernel.AccountID, id kernel.ULID, name string, space kernel.ULID) error {
	attached, err := k.stored(ctx, acct, []kernel.ULID{id}, false)
	if err != nil {
		return err
	}
	modules, err := k.onIntegration(ctx, acct, id)
	if err != nil {
		return err
	}
	all := slices.Concat(attached[id], modules)
	if len(all) == 0 {
		return nil
	}
	stacks, err := s.Targets(ctx, acct, all)
	if err != nil {
		return err
	}
	nodes, err := s.spaces.Tree(ctx, acct)
	if err != nil {
		return err //nolint:wrapcheck // the access domain names the read
	}
	t := index(nodes)
	var lost []string
	isModule := map[kernel.ULID]bool{}
	for _, a := range modules {
		isModule[a.Stack] = true
	}
	for id, st := range stacks {
		if !slices.Contains(Reach(t, st.Space), space) {
			noun := "Stack "
			if isModule[id] {
				noun = "Module "
			}
			lost = append(lost, noun+st.Slug)
		}
	}
	if len(lost) == 0 {
		return nil
	}
	slices.Sort(lost)
	inv := &kernel.Invalid{}
	reasons := make([]string, 0, len(lost))
	for _, l := range lost {
		reason := fmt.Sprintf("%s would no longer reach %s %s.", l, k.noun, name)
		reasons = append(reasons, reason)
		inv.Errors = append(inv.Errors, kernel.FieldError{
			Pointer: "/space", Reason: kernel.ReasonRule, Message: reason,
		})
	}
	inv.Detail = "The move is refused: " + strings.Join(reasons, " ")
	return inv
}
