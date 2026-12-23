package registry

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// shareSteps read the module shares an answer holds: moduleShare's
// array, sharedModulesV2's page and a module view's moduleShares.
type shareSteps struct{ w *harness.World }

func (s *shareSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^the answer lists the module shares "([^"]*)"$`, s.lists)
	sc.Step(`^the answer's module shares hold only the members a consumer reads$`, s.consumerMembers)
	sc.Step(`^the answer's module share (\d+)'s ([\w.]+) is '([^']*)'$`, s.member)
	sc.Step(`^the answer's edge (\d+)'s node is a consumer's view of a shared module$`, s.consumerNode)
	sc.Step(`^the answer's edge (\d+)'s node's ([\w.]+) is '([^']*)'$`, s.nodeMember)
	sc.Step(`^the problem is kept as "([^"]+)"$`, s.keep)
	sc.Step(`^the problem is the one kept as "([^"]+)" with "([^"]+)" in place of "([^"]+)"$`, s.sameBut)
}

// share is one ModuleShare as an answer carries it.
type share struct {
	ID     string          `json:"id"`
	From   shareScope      `json:"from"`
	To     shareScope      `json:"to"`
	Module json.RawMessage `json:"module"`
}

type shareScope struct {
	Account struct {
		Subdomain string `json:"subdomain"`
	} `json:"account"`
	Space *struct {
		ID string `json:"id"`
	} `json:"space"`
}

// label is sh as a scenario writes it: <module> <account>/<space> >
// <account>[/<space>], a scope with no space naming its account alone.
func (sh share) label() string {
	var m struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(sh.Module, &m)
	scope := func(sc shareScope) string {
		if sc.Space == nil {
			return sc.Account.Subdomain
		}
		return sc.Account.Subdomain + "/" + sc.Space.ID
	}
	return m.ID + " " + scope(sh.From) + " > " + scope(sh.To)
}

// shares reads the last answer's module shares, as raw objects and as
// shares: the array itself, a page's items or a module's moduleShares.
func (s *shareSteps) shares() ([]map[string]json.RawMessage, []share, error) {
	r := s.w.Last()
	if r.Status != http.StatusOK {
		return nil, nil, fmt.Errorf("%w: answered %d: %s", harness.ErrStep, r.Status, r.Body)
	}
	raw := json.RawMessage(r.Body)
	var obj map[string]json.RawMessage
	if json.Unmarshal(r.Body, &obj) == nil {
		switch {
		case obj["items"] != nil:
			raw = obj["items"]
		case obj["moduleShares"] != nil:
			raw = obj["moduleShares"]
		default:
			return nil, nil, fmt.Errorf("%w: no module shares in %s", harness.ErrStep, r.Body)
		}
	}
	var objs []map[string]json.RawMessage
	var out []share
	if json.Unmarshal(raw, &objs) != nil || json.Unmarshal(raw, &out) != nil {
		return nil, nil, fmt.Errorf("%w: no module shares in %s", harness.ErrStep, r.Body)
	}
	return objs, out, nil
}

// lists checks the last answer's module shares against want, labels as
// share.label writes them, comma-separated, in any order, each with an ID.
func (s *shareSteps) lists(want string) error {
	_, got, err := s.shares()
	if err != nil {
		return err
	}
	labels := make([]string, 0, len(got))
	for _, sh := range got {
		if sh.ID == "" {
			return fmt.Errorf("%w: a share has no ID: %s", harness.ErrStep, s.w.Last().Body)
		}
		labels = append(labels, sh.label())
	}
	exp := []string{}
	if w := s.w.Resolve(want); w != "" {
		for l := range strings.SplitSeq(w, ",") {
			exp = append(exp, strings.TrimSpace(l))
		}
	}
	slices.Sort(labels)
	slices.Sort(exp)
	if !slices.Equal(labels, exp) {
		return fmt.Errorf("%w: the shares are %q, want %q", harness.ErrStep, labels, exp)
	}
	return nil
}

// consumerMembers checks that every share of the last answer holds the
// members a consumer of a shared module reads and no other: a share's
// id, from, to and module; a scope's account and space; a space's id,
// name and parentSpace; and a module's id, name, description, labels,
// current and latest.
//
// ref: decision 0014 § "Sharing"
func (s *shareSteps) consumerMembers() error {
	objs, _, err := s.shares()
	if err != nil {
		return err
	}
	only := func(what string, raw json.RawMessage, allowed ...string) error {
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			return fmt.Errorf("%w: %s is no object: %s", harness.ErrStep, what, raw)
		}
		for _, k := range slices.Sorted(maps.Keys(m)) {
			if !slices.Contains(allowed, k) {
				return fmt.Errorf("%w: %s holds %q: %s", harness.ErrStep, what, k, raw)
			}
		}
		return nil
	}
	for _, o := range objs {
		raw, _ := json.Marshal(o)
		if err := only("a share", raw, "id", "from", "to", "module"); err != nil {
			return err
		}
		if err := only("a share's module", o["module"],
			"id", "name", "description", "labels", "current", "latest"); err != nil {
			return err
		}
		for _, side := range []string{"from", "to"} {
			var sc map[string]json.RawMessage
			if json.Unmarshal(o[side], &sc) != nil {
				return fmt.Errorf("%w: no %s in %s", harness.ErrStep, side, raw)
			}
			if err := only("a share's "+side, o[side], "account", "space"); err != nil {
				return err
			}
			if err := only("a share's "+side+" account", sc["account"], "subdomain"); err != nil {
				return err
			}
			if sc["space"] != nil {
				if err := only("a share's "+side+" space", sc["space"], "id", "name", "parentSpace"); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

// member checks the member name, a dotted path of object members, of the
// last answer's share at index against want as JSON, with each {name}
// resolved.
func (s *shareSteps) member(index int, name, want string) error {
	objs, _, err := s.shares()
	if err != nil {
		return err
	}
	if index >= len(objs) {
		return fmt.Errorf("%w: no share %d of %d", harness.ErrStep, index, len(objs))
	}
	raw, _ := json.Marshal(objs[index])
	var g, w any
	if json.Unmarshal(raw, &g) != nil || json.Unmarshal([]byte(s.w.Resolve(want)), &w) != nil {
		return fmt.Errorf("%w: %s is not %s: %s", harness.ErrStep, name, want, raw)
	}
	for key := range strings.SplitSeq(name, ".") {
		obj, _ := g.(map[string]any)
		g = obj[key]
	}
	if !reflect.DeepEqual(g, w) {
		return fmt.Errorf("%w: share %d's %s is not %s: %s", harness.ErrStep, index, name, want, raw)
	}
	return nil
}

// problem is the last answer's problem without its instance, which names
// the request alone.
func (s *shareSteps) problem() (map[string]json.RawMessage, error) {
	var p map[string]json.RawMessage
	r := s.w.Last()
	if json.Unmarshal(r.Body, &p) != nil || p["type"] == nil {
		return nil, fmt.Errorf("%w: no problem: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	delete(p, "instance")
	return p, nil
}

// keep keeps the last answer's problem under name.
func (s *shareSteps) keep(name string) error {
	p, err := s.problem()
	if err != nil {
		return err
	}
	b, _ := json.Marshal(p)
	s.w.IDs["problem:"+name] = string(b)
	return nil
}

// sameBut checks that the last answer's problem is the one kept as name
// once every quoted was in it is the quoted now.
func (s *shareSteps) sameBut(name, now, was string) error {
	kept, ok := s.w.IDs["problem:"+name]
	if !ok {
		return fmt.Errorf("%w: no problem kept as %q", harness.ErrStep, name)
	}
	p, err := s.problem()
	if err != nil {
		return err
	}
	b, _ := json.Marshal(p)
	quoted := func(v string) string { q, _ := json.Marshal(v); return strings.Trim(string(q), `"`) }
	want := strings.ReplaceAll(kept, `\"`+quoted(was)+`\"`, `\"`+quoted(now)+`\"`)
	if string(b) != want {
		return fmt.Errorf("%w: the problem is %s, want %s", harness.ErrStep, b, want)
	}
	return nil
}

// node is the node of the last answer's search edge at index, decoded.
func (s *shareSteps) node(index int) (map[string]any, error) {
	r := s.w.Last()
	var page struct {
		Edges []struct {
			Node map[string]any `json:"node"`
		} `json:"edges"`
	}
	if r.Status != http.StatusOK || json.Unmarshal(r.Body, &page) != nil {
		return nil, fmt.Errorf("%w: not a search page: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	if index >= len(page.Edges) {
		return nil, fmt.Errorf("%w: no edge %d of %d: %s", harness.ErrStep, index, len(page.Edges), r.Body)
	}
	return page.Edges[index].Node, nil
}

// nodeMember checks the member name, a dotted path of object members, of
// the node of the last answer's search edge at index against want as JSON,
// with each {name} resolved.
func (s *shareSteps) nodeMember(index int, name, want string) error {
	n, err := s.node(index)
	if err != nil {
		return err
	}
	var w any
	if json.Unmarshal([]byte(s.w.Resolve(want)), &w) != nil {
		return fmt.Errorf("%w: %s is no JSON", harness.ErrStep, want)
	}
	var g any = n
	for key := range strings.SplitSeq(name, ".") {
		obj, _ := g.(map[string]any)
		g = obj[key]
	}
	if !reflect.DeepEqual(g, w) {
		return fmt.Errorf("%w: edge %d's node's %s is %v, not %s", harness.ErrStep, index, name, g, want)
	}
	return nil
}

// consumerNode checks that the node of the last answer's search edge at
// index holds a consumer's view of a shared module: every member other
// than those a consumer reads takes its empty value, and so does every
// member of its versions other than a shared version's.
//
// ref: decision 0014 § "Sharing"
func (s *shareSteps) consumerNode(index int) error {
	n, err := s.node(index)
	if err != nil {
		return err
	}
	read := []string{
		"id", "name", "description", "labels", "terraformProvider", "ownerSubdomain",
		"space", "spaceDetails", "current", "latest", "provider", "workflowTool",
	}
	version := []string{"id", "metadata", "notes", "number", "state", "yankNote", "yanked", "yankedBy"}
	if err := onlyEmpty("the node", n, read); err != nil {
		return err
	}
	for _, v := range []string{"current", "latest"} {
		if obj, ok := n[v].(map[string]any); ok {
			if err := onlyEmpty("the node's "+v, obj, version); err != nil {
				return err
			}
		}
	}
	return nil
}

// onlyEmpty checks that every member of obj outside kept is empty: false,
// zero, "", an empty list or an object of empty members.
func onlyEmpty(what string, obj map[string]any, kept []string) error {
	var empty func(v any) bool
	empty = func(v any) bool {
		switch x := v.(type) {
		case nil:
			return true
		case bool:
			return !x
		case float64:
			return x == 0
		case string:
			return x == ""
		case []any:
			return len(x) == 0
		case map[string]any:
			for _, m := range x {
				if !empty(m) {
					return false
				}
			}
			return true
		}
		return false
	}
	for _, k := range slices.Sorted(maps.Keys(obj)) {
		if !slices.Contains(kept, k) && !empty(obj[k]) {
			return fmt.Errorf("%w: %s holds %s = %v", harness.ErrStep, what, k, obj[k])
		}
	}
	return nil
}
