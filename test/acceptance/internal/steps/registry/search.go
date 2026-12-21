package registry

import (
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"slices"
	"strconv"

	"github.com/cucumber/godog"

	"github.com/weaveplatform/infraweave/test/acceptance/internal/harness"
)

// searchSteps read a module search's suggestions: the fields it offers
// and a hierarchy field's nodes.
type searchSteps struct{ w *harness.World }

func (s *searchSteps) register(sc *godog.ScenarioContext) {
	sc.Step(`^the answer suggests exactly the fields:$`, s.fields)
	sc.Step(`^the answer's (\w+) suggestion "([^"]+)" sits under "([^"]+)"$`, s.under)
	sc.Step(`^the short hash of the commit "(\w+)" is kept as "(\w+)"$`, s.short)
}

// short keeps as key the first seven characters of the commit hash kept
// as commit, the form a module search's commit field matches.
func (s *searchSteps) short(commit, key string) error {
	h := s.w.IDs[commit]
	if len(h) != 40 {
		return fmt.Errorf("%w: %q keeps no commit hash: %q", harness.ErrStep, commit, h)
	}
	s.w.IDs[key] = h[:7]
	return nil
}

// suggestedField is one field of a suggestions answer.
type suggestedField struct {
	Name       string  `json:"name"`
	Type       *string `json:"type"`
	Orderable  bool    `json:"orderable"`
	Filterable bool    `json:"filterable"`
	Hierarchy  *struct {
		Values []struct {
			ID       string  `json:"id"`
			ParentID *string `json:"parentId"`
		} `json:"values"`
	} `json:"possibleValuesHierarchy"`
}

// suggested is the last answer's fields.
func (s *searchSteps) suggested() ([]suggestedField, error) {
	var out struct {
		Fields []suggestedField `json:"fields"`
	}
	r := s.w.Last()
	if json.Unmarshal(r.Body, &out) != nil || r.Status != http.StatusOK {
		return nil, fmt.Errorf("%w: not suggestions: %d %s", harness.ErrStep, r.Status, r.Body)
	}
	return out.Fields, nil
}

// fields checks that the answer offers the table's fields and no other,
// in its order, each with its type, empty for one that only orders, and
// whether it orders and filters.
func (s *searchSteps) fields(table *godog.Table) error {
	got, err := s.suggested()
	if err != nil {
		return err
	}
	var have, want []string
	for _, f := range got {
		t := ""
		if f.Type != nil {
			t = *f.Type
		}
		have = append(have, fmt.Sprintf("%s %s %t %t", f.Name, t, f.Orderable, f.Filterable))
	}
	for _, row := range table.Rows[1:] {
		c := row.Cells
		orders, err := strconv.ParseBool(c[2].Value)
		if err != nil {
			return fmt.Errorf("%w: orderable %q: %w", harness.ErrStep, c[2].Value, err)
		}
		filters, err := strconv.ParseBool(c[3].Value)
		if err != nil {
			return fmt.Errorf("%w: filterable %q: %w", harness.ErrStep, c[3].Value, err)
		}
		want = append(want, fmt.Sprintf("%s %s %t %t", c[0].Value, c[1].Value, orders, filters))
	}
	if !reflect.DeepEqual(have, want) {
		return fmt.Errorf("%w: the fields are\n%v\nwant\n%v", harness.ErrStep, have, want)
	}
	return nil
}

// under checks that field's node id names parent as its parent.
func (s *searchSteps) under(field, id, parent string) error {
	got, err := s.suggested()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(got, func(f suggestedField) bool { return f.Name == field })
	if i < 0 || got[i].Hierarchy == nil {
		return fmt.Errorf("%w: no hierarchy suggestions for %s", harness.ErrStep, field)
	}
	for _, n := range got[i].Hierarchy.Values {
		if n.ID == id {
			if n.ParentID == nil || *n.ParentID != parent {
				return fmt.Errorf("%w: %s's parent is %v, want %s", harness.ErrStep, id, n.ParentID, parent)
			}
			return nil
		}
	}
	return fmt.Errorf("%w: %s suggests no node %s", harness.ErrStep, field, id)
}
