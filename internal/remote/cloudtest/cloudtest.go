// Package cloudtest is a fake R3V-Cloud for tests: the small keys (with
// conditional writes), folders, the presigned URLs it hands out and the
// storage they point at, which objects a project lacks, file locks
// (branch moves carrying the paths they change, checked against them), the
// bulk reads (keys/read, listings with values), a team's Activity
// (/events) and the person's name (PATCH /v1/me), or an older service
// without the bulk reads and events (Old); it counts the requests
// (Requests). Like the service, a member's record (members/<id>.json) is
// written only by that member or an admin, and a project deleted (its
// project.json deleted) is kept out of everyone's reach until an admin
// restores it (POST …/projects/<pid>/restore). Storage cleanup's calls
// (a project's contents listed, copied to and from its trash, deleted) are
// owners' and admins' only, as are the team's gc/ keys but for the leases
// anyone writes; SetClock sets the time writes are stamped with.
package cloudtest

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// Owner is the member the default session ("token") is.
const Owner = "0000000000000000000000000000000a"

// Fake is a fake hosted team.
type Fake struct {
	// Address is the team's address (to connect to).
	Address string
	// Service is the service's address (https://<host>).
	Service string

	mu      sync.Mutex
	members map[string]member // by session token
	locks   map[string]map[string]*lock
	// BranchBodies counts branch moves by their form ("branch", "plain").
	BranchBodies map[string]int
	// Down: the service can't be reached (connections dropped).
	Down atomic.Bool
	// Old: an older service, without the bulk reads (keys/read answers 404,
	// listings leave values out) and without /events.
	Old atomic.Bool
	// PageKeys and ReadBytes: a values listing's page (1000 keys) and how
	// many bytes of values keys/read gives before "later" (4 MB), smaller
	// for tests.
	PageKeys, ReadBytes int

	requests map[string]int
	kv       map[string][]byte
	events   []map[string]any
	deleted  map[string]bool // projects deleted, kept to restore
	// EventsDays: the days the last /events asked for.
	EventsDays string
	// Failing: the service answers 500 to the requests it names (as
	// Requests names them), while it says so.
	Failing func(what string) bool

	clock    func() time.Time
	modified map[string]time.Time // when each key was written
}

// SetClock sets the time writes are stamped with from now on (nil: the
// time it is), as listings tell it.
func (f *Fake) SetClock(clock func() time.Time) {
	f.mu.Lock()
	f.clock = clock
	f.mu.Unlock()
}

// now is the time a write is stamped with (f.mu held).
func (f *Fake) now() time.Time {
	if f.clock != nil {
		return f.clock()
	}
	return time.Now()
}

// Has says whether the team's storage has key (contents or not).
func (f *Fake) Has(key string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	_, ok := f.kv[key]
	return ok
}

// Keys lists the keys under prefix, in order.
func (f *Fake) Keys(prefix string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for k := range f.kv {
		if strings.HasPrefix(k, prefix) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out
}

// Requests counts the requests to the service by what they were ("GET
// key", "GET keys", "GET keys values", "POST keys/read", "GET folders",
// "GET events", …), since the last ResetRequests.
func (f *Fake) Requests() map[string]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]int{}
	for k, v := range f.requests {
		out[k] = v
	}
	return out
}

// Total is how many requests the service got (presigned transfers left
// out), since the last ResetRequests.
func (f *Fake) Total() int {
	n := 0
	for _, v := range f.Requests() {
		n += v
	}
	return n
}

func (f *Fake) ResetRequests() {
	f.mu.Lock()
	f.requests = map[string]int{}
	f.mu.Unlock()
}

// SetEvents sets what /events answers (the service makes them from the
// team's logs and its index; the fake hands these out as they are).
func (f *Fake) SetEvents(items []map[string]any) {
	f.mu.Lock()
	f.events = items
	f.mu.Unlock()
}

// what names a request to the service, for Requests.
func what(method, rest string, q url.Values) string {
	switch {
	case rest == "/keys/read" && method == "POST":
		return "POST keys/read"
	case strings.HasPrefix(rest, "/keys/"):
		return method + " key"
	case rest == "/keys" && q.Get("values") == "1":
		return method + " keys values"
	case strings.HasPrefix(rest, "/projects/"):
		parts := strings.Split(rest, "/")
		return method + " projects/" + parts[len(parts)-1]
	}
	return method + " " + strings.TrimPrefix(rest, "/")
}

type member struct {
	id    string
	admin bool
	name  string // the account's display name (PATCH /v1/me)
}

type lock struct {
	Path      string `json:"path"`
	Prefix    bool   `json:"prefix"`
	MemberID  string `json:"memberId"`
	Workspace string `json:"workspace"`
	Since     int64  `json:"since"`
}

// New starts a fake hosted team (closed with the test) and returns its
// address (to connect to), the session token set in the environment.
func New(t testing.TB) string { return NewFake(t).Address }

// NewFake starts a fake hosted team; the session in the environment is the
// owner's ("token").
func NewFake(t testing.TB) *Fake {
	t.Helper()
	f := &Fake{members: map[string]member{"token": {id: Owner, admin: true}}, locks: map[string]map[string]*lock{},
		BranchBodies: map[string]int{}, requests: map[string]int{}, deleted: map[string]bool{}, modified: map[string]time.Time{},
		kv: map[string][]byte{}}
	kv := f.kv
	tags := map[string]int{}
	n := 0
	var srv *httptest.Server
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f.Down.Load() {
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					conn.Close()
					return
				}
			}
		}
		ep := r.URL.EscapedPath()
		body, _ := io.ReadAll(r.Body)
		f.mu.Lock()
		defer f.mu.Unlock()
		if rest, ok := strings.CutPrefix(ep, "/r2/"); ok {
			key, _ := url.PathUnescape(rest)
			if r.Method == "PUT" {
				if _, there := kv[key]; there && r.Header.Get("if-none-match") == "*" {
					w.WriteHeader(412)
					return
				}
				kv[key] = body
				f.modified[key] = f.now()
				return
			}
			data, there := kv[key]
			if !there {
				w.WriteHeader(404)
				return
			}
			w.Write(data)
			return
		}
		me, ok := f.members[strings.TrimPrefix(r.Header.Get("authorization"), "Bearer ")]
		if !ok {
			w.WriteHeader(401)
			return
		}
		if ep == "/v1/me" {
			f.requests[r.Method+" me"]++
			if r.Method == "PATCH" {
				var req struct{ Name *string }
				if json.Unmarshal(body, &req) != nil || req.Name == nil || strings.TrimSpace(*req.Name) == "" || len(*req.Name) > 100 {
					w.WriteHeader(400)
					json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "bad_request", "message": "A name needs 1 to 100 characters."}})
					return
				}
				me.name = strings.TrimSpace(*req.Name)
				f.members[strings.TrimPrefix(r.Header.Get("authorization"), "Bearer ")] = me
				json.NewEncoder(w).Encode(map[string]bool{"ok": true})
				return
			}
			role := "member"
			if me.admin {
				role = "owner"
			}
			json.NewEncoder(w).Encode(map[string]any{"user": map[string]string{"id": "u" + me.id, "email": me.id + "@example.test", "name": me.name},
				"teams": []map[string]string{{"id": "t", "name": "Team", "role": role, "memberId": me.id}}})
			return
		}
		rest, ok := strings.CutPrefix(ep, "/v1/teams/t")
		if !ok {
			w.WriteHeader(404)
			return
		}
		f.requests[what(r.Method, rest, r.URL.Query())]++
		if f.Failing != nil && f.Failing(what(r.Method, rest, r.URL.Query())) {
			w.WriteHeader(500)
			return
		}
		old := f.Old.Load()
		switch {
		case rest == "/keys/read" && r.Method == "POST":
			if old {
				w.WriteHeader(404)
				return
			}
			f.readKeys(w, body, kv, tags, f.deleted)
		case rest == "/events" && r.Method == "GET":
			if old {
				w.WriteHeader(404)
				return
			}
			f.EventsDays = r.URL.Query().Get("days")
			items := f.events
			if items == nil {
				items = []map[string]any{}
			}
			json.NewEncoder(w).Encode(map[string]any{"items": items})
		case rest == "/keys" && f.deleted[projectOf(r.URL.Query().Get("prefix")+"x")]:
			// A deleted project: nothing left for its deleting admin, out
			// of reach for anyone else.
			if !me.admin {
				w.WriteHeader(404)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"items": []any{}, "more": false})
		case rest == "/keys" && !me.admin && gcAdmins("GET", r.URL.Query().Get("prefix")+"x"):
			w.WriteHeader(403)
		case rest == "/keys" && r.URL.Query().Get("values") == "1" && !old:
			f.listValues(w, r.URL.Query(), kv, tags)
		case strings.HasPrefix(rest, "/keys/"):
			k, _ := url.PathUnescape(strings.TrimPrefix(rest, "/keys/"))
			if !me.admin && gcAdmins(r.Method, k) {
				w.WriteHeader(403)
				return
			}
			data, there := kv[k]
			tag := fmt.Sprintf(`"%d"`, tags[k])
			if pid := projectOf(k); f.deleted[pid] {
				// Kept to restore: its admin's deleting the rest is done
				// already; anything else, as if it weren't there.
				if r.Method == "DELETE" && me.admin {
					return
				}
				w.WriteHeader(404)
				return
			} else if r.Method == "DELETE" && pid != "" && k == "projects/"+pid+"/project.json" && there {
				if !me.admin {
					w.WriteHeader(403)
					return
				}
				f.deleted[pid] = true // (its keys stay, out of reach)
				return
			}
			switch r.Method {
			case "GET", "HEAD":
				if !there || !listed(kv, k) {
					w.WriteHeader(404)
					return
				}
				w.Header().Set("etag", tag)
				if r.Method == "GET" {
					w.Write(data)
				}
			case "PUT":
				if !me.admin && (adminsOnly(k) || othersRecord(k, me.id)) {
					w.WriteHeader(403)
					return
				}
				if c := r.Header.Get("if-none-match"); c == "*" && there {
					w.WriteHeader(412)
					return
				}
				if c := r.Header.Get("if-match"); c != "" && (!there || c != tag) {
					w.WriteHeader(412)
					return
				}
				if pid, ok := branchKey(k); ok {
					var changed []string
					if body, changed, ok = f.branchMove(w, r, kv, body, pid, me); !ok {
						return
					}
					defer f.freeShared(pid, me.id, changed)
				}
				kv[k] = body
				f.modified[k] = f.now()
				n++
				tags[k] = n
			case "DELETE":
				if !there {
					w.WriteHeader(404)
					return
				}
				delete(kv, k)
			}
		case rest == "/keys":
			prefix, after := r.URL.Query().Get("prefix"), r.URL.Query().Get("after")
			var keys []string
			for k := range kv {
				if strings.HasPrefix(k, prefix) && k > after {
					keys = append(keys, k)
				}
			}
			sort.Strings(keys)
			type item struct {
				Key      string `json:"key"`
				Size     int64  `json:"size"`
				Modified string `json:"modified"`
			}
			out := struct {
				Items []item `json:"items"`
				More  bool   `json:"more"`
			}{Items: []item{}}
			for _, k := range keys {
				out.Items = append(out.Items, item{k, int64(len(kv[k])), f.modified[k].UTC().Format(time.RFC3339)})
			}
			json.NewEncoder(w).Encode(out)
		case rest == "/folders":
			dir := r.URL.Query().Get("dir")
			seen := map[string]bool{}
			out := []string{}
			for k := range kv {
				if after, ok := strings.CutPrefix(k, dir); ok {
					if i := strings.Index(after, "/"); i > 0 && !seen[after[:i]] && !f.deleted[after[:i]] {
						seen[after[:i]] = true
						out = append(out, dir+after[:i+1])
					}
				}
			}
			json.NewEncoder(w).Encode(out)
		case strings.HasPrefix(rest, "/projects/") && strings.HasSuffix(rest, "/restore") && r.Method == "POST":
			pid := strings.TrimSuffix(strings.TrimPrefix(rest, "/projects/"), "/restore")
			switch {
			case !me.admin:
				w.WriteHeader(403)
			case !f.deleted[pid]:
				w.WriteHeader(404)
			default:
				delete(f.deleted, pid)
				json.NewEncoder(w).Encode(map[string]bool{"ok": true})
			}
		case strings.HasPrefix(rest, "/projects/") && f.deleted[strings.SplitN(strings.TrimPrefix(rest, "/projects/"), "/", 2)[0]]:
			w.WriteHeader(404) // a deleted project's contents and locks: out of reach
		case strings.HasPrefix(rest, "/projects/") && strings.Contains(rest, "/contents"):
			f.contentsCall(w, r, kv, rest, body, me)
		case strings.HasSuffix(rest, "/urls"):
			pid := strings.TrimSuffix(strings.TrimPrefix(rest, "/projects/"), "/urls")
			var req struct {
				Put []struct{ Key string }
				Get []string
			}
			json.Unmarshal(body, &req)
			out := map[string][]string{"put": {}, "get": {}}
			for _, p := range req.Put {
				out["put"] = append(out["put"], srv.URL+"/r2/"+url.PathEscape("projects/"+pid+"/"+p.Key))
			}
			for _, g := range req.Get {
				out["get"] = append(out["get"], srv.URL+"/r2/"+url.PathEscape("projects/"+pid+"/"+g))
			}
			json.NewEncoder(w).Encode(out)
		case strings.HasSuffix(rest, "/missing"):
			pid := strings.TrimSuffix(strings.TrimPrefix(rest, "/projects/"), "/missing")
			var req struct{ Hashes []string }
			json.Unmarshal(body, &req)
			miss := []string{}
			for _, h := range req.Hashes {
				if _, there := kv["projects/"+pid+"/objects/"+h[:2]+"/"+h[2:]]; !there {
					miss = append(miss, h)
				}
			}
			json.NewEncoder(w).Encode(map[string][]string{"missing": miss})
		case strings.Contains(rest, "/locks"):
			f.locksCall(w, r, kv, rest, body, me)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	t.Setenv("R3V_CLOUD_TOKEN", "token")
	f.Service = srv.URL
	f.Address = "r3v-cloud+" + srv.URL + "/v1/teams/t"
	return f
}

// AddMember lets a session (token) in as a member (id: 32 hex
// characters); admins may break locks.
func (f *Fake) AddMember(token, id string, admin bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.members[token] = member{id: id, admin: admin}
}

// Locks lists a project's locks: path -> member id.
func (f *Fake) Locks(pid string) map[string]string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := map[string]string{}
	for p, l := range f.locks[pid] {
		out[p] = l.MemberID
	}
	return out
}

// Deleted says whether project pid is deleted (kept, to restore).
func (f *Fake) Deleted(pid string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.deleted[pid]
}

// projectOf is the project a key is under ("" if none).
func projectOf(k string) string {
	parts := strings.SplitN(k, "/", 3)
	if len(parts) == 3 && parts[0] == "projects" && len(parts[1]) == 32 {
		return parts[1]
	}
	return ""
}

// adminsOnly: team-level keys only owners and admins write, as the
// service has it (the archived projects' record, the sections).
func adminsOnly(k string) bool { return k == "archived.json" || k == "sections.json" }

// gcAdmins: the team's cleanup keys (gc/), owners' and admins' but for
// writing and deleting a lease (gc/leases/), which anyone who writes does.
func gcAdmins(method, k string) bool {
	if !strings.HasPrefix(k, "gc/") {
		return false
	}
	return !strings.HasPrefix(k, "gc/leases/") || method == "GET" || method == "HEAD"
}

// cleanupContent: the keys of a project's contents, as the service checks
// them (relative to the project).
var cleanupContent = regexp.MustCompile(`^(objects/[0-9a-f]{2}/[0-9a-f]{62}|chunked/[0-9a-f]{64}|snapshots/[0-9a-f]{64}\.json)$`)

// contentsCall answers storage cleanup's calls, owners' and admins' only:
// GET …/projects/<pid>/contents?after= (its contents and trash, keys
// relative to it, PageKeys or 1000 a page), POST …/contents/copy {src, dst}
// and …/contents/delete {keys}.
func (f *Fake) contentsCall(w http.ResponseWriter, r *http.Request, kv map[string][]byte, rest string, body []byte, me member) {
	pid, tail, _ := strings.Cut(strings.TrimPrefix(rest, "/projects/"), "/contents")
	if !me.admin {
		w.WriteHeader(403)
		json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "forbidden", "message": "Storage cleanup is for owners and admins."}})
		return
	}
	if _, ok := kv["projects/"+pid+"/project.json"]; !ok {
		w.WriteHeader(404)
		return
	}
	base := "projects/" + pid + "/"
	ok := func(k string) bool { return cleanupContent.MatchString(k) || strings.HasPrefix(k, "trash/") }
	switch {
	case r.Method == "GET" && tail == "":
		after := r.URL.Query().Get("after")
		var keys []string
		for k := range kv {
			if rel, in := strings.CutPrefix(k, base); in && rel > after && (contentsKey(k) || strings.HasPrefix(rel, "trash/")) {
				keys = append(keys, rel)
			}
		}
		sort.Strings(keys)
		page := f.PageKeys
		if page == 0 {
			page = 1000
		}
		items := []map[string]any{}
		for i, k := range keys {
			if i == page {
				break
			}
			items = append(items, map[string]any{"key": k, "size": len(kv[base+k]),
				"modified": f.modified[base+k].UTC().Format(time.RFC3339)})
		}
		json.NewEncoder(w).Encode(map[string]any{"items": items, "more": len(keys) > page})
	case r.Method == "POST" && tail == "/copy":
		var req struct{ Src, Dst string }
		if json.Unmarshal(body, &req) != nil || !ok(req.Src) || !ok(req.Dst) {
			w.WriteHeader(400)
			return
		}
		data, there := kv[base+req.Src]
		if !there {
			w.WriteHeader(404)
			json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": "not_found", "message": "Not found."}})
			return
		}
		kv[base+req.Dst] = append([]byte(nil), data...)
		f.modified[base+req.Dst] = f.now()
		json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	case r.Method == "POST" && tail == "/delete":
		var req struct{ Keys []string }
		if json.Unmarshal(body, &req) != nil || len(req.Keys) > 1000 {
			w.WriteHeader(400)
			return
		}
		for _, k := range req.Keys {
			if !ok(k) {
				w.WriteHeader(400)
				return
			}
		}
		for _, k := range req.Keys {
			delete(kv, base+k)
			delete(f.modified, base+k)
		}
		json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	default:
		w.WriteHeader(404)
	}
}

// othersRecord: another member's record, which only they (and admins) write.
func othersRecord(k, id string) bool {
	rec, ok := strings.CutPrefix(k, "members/")
	return ok && strings.HasSuffix(rec, ".json") && !strings.Contains(rec, "/") && rec != id+".json"
}

// UserName is the account name a session (token) set (PATCH /v1/me).
func (f *Fake) UserName(token string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.members[token].name
}

func branchKey(k string) (pid string, ok bool) {
	parts := strings.Split(k, "/")
	if len(parts) == 4 && parts[0] == "projects" && parts[2] == "branches" {
		return parts[1], true
	}
	return "", false
}

func locksOn(kv map[string][]byte) bool {
	var info struct{ Locks struct{ On bool } }
	json.Unmarshal(kv["team.json"], &info)
	return info.Locks.On
}

func refuse(w http.ResponseWriter, code, message string, extra map[string]any) {
	e := map[string]any{"code": code, "message": message}
	for k, v := range extra {
		e[k] = v
	}
	w.WriteHeader(409)
	json.NewEncoder(w).Encode(map[string]any{"error": e})
}

// branchMove reads a branch move's body (stored as "<head>\n") and checks
// it against the locks; false when refused (answered).
func (f *Fake) branchMove(w http.ResponseWriter, r *http.Request, kv map[string][]byte, body []byte, pid string,
	me member) ([]byte, []string, bool) {
	if r.Header.Get("content-type") != "application/vnd.r3v.branch+json" {
		f.BranchBodies["plain"]++
		if locksOn(kv) {
			refuse(w, "update_r3v", "this team uses file locks: update R3V", nil)
			return nil, nil, false
		}
		return body, nil, true
	}
	f.BranchBodies["branch"]++
	var mv struct {
		Head    string    `json:"head"`
		Changed *[]string `json:"changed"`
	}
	if json.Unmarshal(body, &mv) != nil || mv.Head == "" || mv.Changed == nil {
		w.WriteHeader(400)
		return nil, nil, false
	}
	if locksOn(kv) {
		var held []map[string]string
		for _, p := range *mv.Changed {
			for _, l := range f.locks[pid] {
				if l.MemberID != me.id && covers(l.Path, p) {
					held = append(held, map[string]string{"path": p, "memberId": l.MemberID})
					break
				}
			}
		}
		if len(held) > 0 {
			refuse(w, "locked", "someone else is editing these files", map[string]any{"locks": held[:min(len(held), 100)]})
			return nil, nil, false
		}
	}
	return []byte(mv.Head + "\n"), *mv.Changed, true
}

// freeShared frees the sharer's own file locks on the paths a share changed
// (folder locks stay).
func (f *Fake) freeShared(pid, memberID string, changed []string) {
	for _, p := range changed {
		if l := f.locks[pid][p]; l != nil && !l.Prefix && l.MemberID == memberID {
			delete(f.locks[pid], p)
		}
	}
}

func covers(lockPath, p string) bool {
	if strings.HasSuffix(lockPath, "/") {
		return strings.HasPrefix(p, lockPath)
	}
	return lockPath == p
}

// locksCall answers …/projects/<pid>/locks[/heartbeat | /<path>].
func (f *Fake) locksCall(w http.ResponseWriter, r *http.Request, kv map[string][]byte, rest string, body []byte, me member) {
	tail := strings.TrimPrefix(rest, "/projects/")
	pid, tail, _ := strings.Cut(tail, "/locks")
	if f.locks[pid] == nil {
		f.locks[pid] = map[string]*lock{}
	}
	locks := f.locks[pid]
	switch {
	case r.Method == "GET" && tail == "":
		items := []*lock{}
		for _, l := range locks {
			items = append(items, l)
		}
		sort.Slice(items, func(i, j int) bool { return items[i].Path < items[j].Path })
		json.NewEncoder(w).Encode(map[string]any{"items": items})
	case r.Method == "POST" && tail == "/heartbeat":
		json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	case r.Method == "POST" && tail == "":
		var req struct {
			Lock, Unlock []string
			Workspace    string
		}
		json.Unmarshal(body, &req)
		if len(req.Lock) > 0 && !locksOn(kv) {
			refuse(w, "locks_off", "file locking is off for this team", nil)
			return
		}
		for _, p := range req.Unlock {
			if l := locks[p]; l != nil && l.MemberID == me.id {
				delete(locks, p)
			}
		}
		out := struct {
			Locked  []string            `json:"locked"`
			Refused []map[string]string `json:"refused"`
		}{[]string{}, []map[string]string{}}
		for _, p := range req.Lock {
			by := ""
			for _, l := range locks {
				if l.MemberID == me.id {
					continue
				}
				if covers(l.Path, p) || strings.HasSuffix(p, "/") && strings.HasPrefix(l.Path, p) {
					by = l.MemberID
					break
				}
			}
			if by != "" {
				out.Refused = append(out.Refused, map[string]string{"path": p, "memberId": by})
				continue
			}
			if l := locks[p]; l != nil {
				l.Workspace = req.Workspace // (the member's own: moves to where it was taken last)
			} else {
				locks[p] = &lock{Path: p, Prefix: strings.HasSuffix(p, "/"), MemberID: me.id, Workspace: req.Workspace,
					Since: time.Now().UnixMilli()}
			}
			out.Locked = append(out.Locked, p)
		}
		json.NewEncoder(w).Encode(out)
	case r.Method == "DELETE" && strings.HasPrefix(tail, "/"):
		if !me.admin {
			w.WriteHeader(403)
			return
		}
		p, _ := url.PathUnescape(strings.TrimPrefix(tail, "/"))
		delete(locks, p)
		json.NewEncoder(w).Encode(map[string]bool{"ok": true})
	default:
		w.WriteHeader(404)
	}
}

// listed: like the service, a project's contents (objects, big files'
// lists, versions) are asked about only once its project.json is there.
func listed(kv map[string][]byte, key string) bool {
	parts := strings.SplitN(key, "/", 3)
	if len(parts) < 3 || parts[0] != "projects" {
		return true
	}
	switch strings.SplitN(parts[2], "/", 2)[0] {
	case "objects", "chunked", "snapshots":
		_, ok := kv["projects/"+parts[1]+"/project.json"]
		return ok
	}
	return true
}

// contentsKey: a project's contents, which go through URLs.
func contentsKey(k string) bool {
	parts := strings.SplitN(k, "/", 4)
	if len(parts) < 4 || parts[0] != "projects" {
		return false
	}
	switch parts[2] {
	case "objects", "chunked", "snapshots":
		return true
	}
	return false
}

// readKeys answers POST keys/read {keys}: each key's value and etag,
// missing, or later past ReadBytes.
func (f *Fake) readKeys(w http.ResponseWriter, body []byte, kv map[string][]byte, tags map[string]int, deleted map[string]bool) {
	var req struct{ Keys []string }
	if json.Unmarshal(body, &req) != nil || len(req.Keys) > 1000 {
		w.WriteHeader(400)
		return
	}
	limit := f.ReadBytes
	if limit == 0 {
		limit = 4 << 20
	}
	bytes := 0
	items := []map[string]any{}
	for _, k := range req.Keys {
		data, there := kv[k]
		switch {
		case !there || contentsKey(k) || strings.HasPrefix(k, "pictures/") || deleted[projectOf(k)]:
			items = append(items, map[string]any{"key": k, "missing": true})
		case bytes > limit:
			items = append(items, map[string]any{"key": k, "later": true})
		default:
			bytes += len(data)
			items = append(items, map[string]any{"key": k, "value": string(data), "etag": fmt.Sprintf(`"%d"`, tags[k])})
		}
	}
	json.NewEncoder(w).Encode(map[string]any{"items": items})
}

// listValues answers GET keys?prefix=&after=&values=1: the keys with their
// values (pictures without: binary), PageKeys or about 1 MB a page.
func (f *Fake) listValues(w http.ResponseWriter, q url.Values, kv map[string][]byte, tags map[string]int) {
	prefix, after := q.Get("prefix"), q.Get("after")
	if contentsKey(prefix + "x") {
		w.WriteHeader(400)
		return
	}
	var keys []string
	for k := range kv {
		if strings.HasPrefix(k, prefix) && k > after && !contentsKey(k) {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	page := f.PageKeys
	if page == 0 {
		page = 1000
	}
	items := []map[string]any{}
	bytes, more := 0, false
	for i, k := range keys {
		if i == page || bytes > 1<<20 {
			more = true
			break
		}
		it := map[string]any{"key": k, "etag": fmt.Sprintf(`"%d"`, tags[k]), "size": len(kv[k]),
			"modified": f.modified[k].UTC().Format(time.RFC3339)}
		if strings.HasPrefix(k, "pictures/") {
			it["binary"] = true
		} else {
			it["value"] = string(kv[k])
			bytes += len(kv[k])
		}
		items = append(items, it)
	}
	json.NewEncoder(w).Encode(map[string]any{"items": items, "more": more})
}
