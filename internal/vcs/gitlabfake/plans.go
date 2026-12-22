package gitlabfake

import (
	"net/http"
	"strings"
)

// Subscribe makes the fake GitLab.com, whose subscriptions belong to each
// top-level namespace rather than to the instance, and puts namespace, a
// top-level group's path, on plan, such as free, premium or ultimate. A
// project under a namespace on free is refused a project access token
// with GitLab's 400. Until Subscribe is called the fake is a self-managed
// instance with no licence, whose namespaces all mint.
func (f *Fake) Subscribe(namespace, plan string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.plans == nil {
		f.plans = map[string]string{}
	}
	f.plans[namespace] = plan
}

// topLevel is the top-level namespace of full, a namespace's or a
// project's full path.
func topLevel(full string) string {
	top, _, _ := strings.Cut(full, "/")
	return top
}

// freeTier reports whether the project at full lies under a GitLab.com
// namespace on free. f.mu is held.
func (f *Fake) freeTier(full string) bool {
	return f.plans != nil && f.plans[topLevel(full)] == "free"
}

// metadata answers the instance's metadata: its plan is free on a
// self-managed instance with no licence, and null on GitLab.com, where
// subscriptions belong to namespaces.
func (f *Fake) metadata(w http.ResponseWriter, _ *http.Request) {
	f.mu.Lock()
	var plan any = "free"
	if f.plans != nil {
		plan = nil
	}
	f.mu.Unlock()
	answer(w, http.StatusOK, map[string]any{
		"version": "18.0.0", "revision": "fake", "enterprise": false, "plan": plan,
		"kas": map[string]any{"enabled": false},
	})
}

// namespace answers the namespace the route names by its URL-encoded full
// path, a group subscribed or one holding a project, with its top-level
// namespace's plan on GitLab.com and default on a self-managed instance;
// any other namespace is 404.
func (f *Fake) namespace(w http.ResponseWriter, r *http.Request) {
	full := param(r, "id")
	f.mu.Lock()
	_, known := f.plans[full]
	for _, p := range f.projects {
		known = known || p.namespace == full || strings.HasPrefix(p.namespace, full+"/")
	}
	plan := "default"
	if f.plans != nil {
		plan = or(f.plans[topLevel(full)], "free")
	}
	f.mu.Unlock()
	if !known {
		answer(w, http.StatusNotFound, message("404 Namespace Not Found"))
		return
	}
	path := full[strings.LastIndex(full, "/")+1:]
	answer(w, http.StatusOK, map[string]any{
		"id": 1, "name": path, "path": path, "full_path": full, "kind": "group", "plan": plan,
	})
}
