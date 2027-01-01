package githubfake

import (
	"net/http"
	"slices"
	"strings"

	"github.com/go-chi/chi/v5"
)

// tagRefs answers the query of a repository's tags by their commit's date,
// the newest first, one page: a repository the token does not reach is a
// null with a NOT_FOUND error on a 200, as GitHub answers it.
func (f *Fake) tagRefs(w http.ResponseWriter, r *http.Request, body graphqlRequest) {
	if !strings.Contains(body.Query, "orderBy:{field:TAG_COMMIT_DATE,direction:DESC}") {
		answer(w, http.StatusBadRequest, message("the fake lists tags by commit date alone"))
		return
	}
	owner, _ := body.Variables["owner"].(string)        //nolint:errcheck // absent is no repository
	name, _ := body.Variables["name"].(string)          //nolint:errcheck // as above
	first, _ := body.Variables["first"].(float64)       //nolint:errcheck // absent lists none
	in := r.Context().Value(installKey).(*Installation) //nolint:forcetypeassert // asInstallation binds it
	tok := r.Context().Value(tokenKey).(token)          //nolint:forcetypeassert // as above
	f.mu.Lock()
	repo := f.repos[owner+"/"+name]
	reaches := in.Owner == owner && slices.Contains(in.Repos, name) && (tok.repos == nil || slices.Contains(tok.repos, name))
	f.mu.Unlock()
	if repo == nil || !reaches {
		answer(w, http.StatusOK, map[string]any{
			"data": map[string]any{"repository": nil},
			"errors": []map[string]any{{
				"type": "NOT_FOUND", "path": []string{"repository"},
				"message": "Could not resolve to a Repository with the name '" + owner + "/" + name + "'.",
			}},
		})
		return
	}
	ts, err := repo.Tags()
	if err != nil {
		answer(w, http.StatusInternalServerError, message(err.Error()))
		return
	}
	nodes := make([]map[string]any, 0, len(ts))
	for _, tag := range ts[:min(len(ts), int(first))] {
		target := map[string]any{"oid": tag.Object}
		if tag.Object != tag.Commit {
			target["target"] = map[string]any{"oid": tag.Commit}
		}
		nodes = append(nodes, map[string]any{"name": tag.Name, "target": target})
	}
	answer(w, http.StatusOK, map[string]any{"data": map[string]any{"repository": map[string]any{"refs": map[string]any{"nodes": nodes}}}})
}

// tagObject answers an annotated tag's own object, and 404 for any other ID, a
// commit's included.
func (f *Fake) tagObject(w http.ResponseWriter, r *http.Request) {
	repo := r.Context().Value(repoKey).(*Repo) //nolint:forcetypeassert // reachable sets it
	tag, err := repo.TagObject(chi.URLParam(r, "object"))
	if err != nil {
		answer(w, http.StatusNotFound, message("Not Found"))
		return
	}
	answer(w, http.StatusOK, map[string]any{
		"tag": tag.Name, "sha": tag.Hash.String(), "message": tag.Message,
		"object": map[string]string{"sha": tag.Target.String(), "type": tag.TargetType.String()},
	})
}
