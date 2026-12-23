package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/codemodify/alinux/system-config/engine"
	"github.com/codemodify/alinux/system-config/rpc"
	"github.com/codemodify/alinux/system-config/settings"
)

// server answers the page: it reads and changes the settings through the service, and
// puts the service's questions for a password to the page that made the change.
type server struct {
	service rpc.Service

	mu        sync.Mutex
	questions map[int]chan answer
	next      int
}

// answer is the page's to a question: the password, or a refusal.
type answer struct {
	ID     int    `json:"id"`
	Answer string `json:"answer"`
	OK     bool   `json:"ok"`
}

// waitAnswer is how long a question waits for the person.
var waitAnswer = 5 * time.Minute

// failure is an error as the page shows it: about a field, or the whole change.
type failure struct {
	Code    string `json:"code,omitempty"`
	Field   string `json:"field,omitempty"`
	Message string `json:"message"`
}

func failed(err error) *failure {
	if err == nil {
		return nil
	}
	var known *settings.Error
	if errors.As(err, &known) {
		return &failure{Code: known.Code, Field: known.Field, Message: known.Message}
	}
	return &failure{Message: err.Error()}
}

// routes are the page's API, all under /api/.
func (s *server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/areas", s.areas)
	mux.HandleFunc("GET /api/watch", s.watch)
	mux.HandleFunc("POST /api/apply", s.apply)
	mux.HandleFunc("POST /api/answer", s.answer)
	mux.HandleFunc("POST /api/keep", s.keep)
	mux.HandleFunc("POST /api/undo", s.undo)
	mux.HandleFunc("GET /api/history", s.history)
	mux.HandleFunc("POST /api/command", s.command)
	mux.HandleFunc("GET /api/approval", s.approval)
}

// approval is how long an administrator's approval of this program's changes still
// holds, in seconds: the page says so beside its title.
func (s *server) approval(w http.ResponseWriter, r *http.Request) {
	var left time.Duration
	if a, ok := s.service.(rpc.Approvals); ok {
		left, _ = a.Approval(r.Context())
	}
	reply(w, map[string]int{"left": int(left / time.Second)})
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	json.NewEncoder(w).Encode(v)
}

func (s *server) areas(w http.ResponseWriter, r *http.Request) {
	areas, err := s.service.Areas(r.Context())
	reply(w, struct {
		Areas []settings.Area `json:"areas"`
		Error *failure        `json:"error,omitempty"`
	}{areas, failed(err)})
}

// stream writes lines of JSON to the page as they come, each at once.
type stream struct {
	mu sync.Mutex
	w  http.ResponseWriter
}

func newStream(w http.ResponseWriter, kind string) *stream {
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)
	return &stream{w: w}
}

func (s *stream) line(prefix string, v any) {
	text, err := json.Marshal(v)
	if err != nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.w.Write(append(append([]byte(prefix), text...), '\n'))
	if prefix != "" {
		s.w.Write([]byte("\n")) // an event of server-sent events ends with an empty line
	}
	if f, ok := s.w.(http.Flusher); ok {
		f.Flush()
	}
}

// watch sends an area as server-sent events, now and at each change, until the page
// goes. An area that can not be read says why, and is tried again.
func (s *server) watch(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Query().Get("area")
	out := newStream(w, "text/event-stream")
	for {
		err := s.service.Watch(r.Context(), id, func(a settings.Area) { out.line("data: ", a) })
		if r.Context().Err() != nil {
			return
		}
		out.line("event: failure\ndata: ", failed(err))
		select {
		case <-r.Context().Done():
			return
		case <-time.After(3 * time.Second):
		}
	}
}

type streamKey struct{}

// apply makes a change, and answers with lines of JSON as it goes: {"progress"} for a
// long action's output, {"question","id"} for a password the page answers through
// /api/answer, and last {"done", "pending", "error"}.
func (s *server) apply(w http.ResponseWriter, r *http.Request) {
	var request settings.Request
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&request); err != nil {
		http.Error(w, "not a change: "+err.Error(), http.StatusBadRequest)
		return
	}
	out := newStream(w, "application/x-ndjson")
	ctx := context.WithValue(r.Context(), streamKey{}, out)
	pending, err := s.service.Apply(ctx, request, func(line string) { out.line("", map[string]string{"progress": line}) })
	out.line("", struct {
		Done    bool           `json:"done"`
		Pending *pendingChange `json:"pending,omitempty"`
		Error   *failure       `json:"error,omitempty"`
	}{true, pendingOf(pending), failed(err)})
}

// pendingChange is a change to keep within its time, or have reversed.
type pendingChange struct {
	ID      int    `json:"id"`
	Title   string `json:"title"`
	Seconds int    `json:"seconds"` // left to keep it
	// Trial is a change tried for now, which waits for the end of the session.
	Trial bool `json:"trial,omitempty"`
}

func pendingOf(p *engine.Pending) *pendingChange {
	if p == nil {
		return nil
	}
	return &pendingChange{ID: p.ID, Title: p.Title, Seconds: max(int(time.Until(p.Until).Seconds()), 0), Trial: p.Trial}
}

// ask puts the service's question to the page whose change it is, and waits for its
// answer.
func (s *server) ask(ctx context.Context, question string) ([]byte, bool) {
	out, _ := ctx.Value(streamKey{}).(*stream)
	if out == nil {
		return nil, false
	}
	s.mu.Lock()
	if s.questions == nil {
		s.questions = map[int]chan answer{}
	}
	s.next++
	id, heard := s.next, make(chan answer, 1)
	s.questions[id] = heard
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.questions, id)
		s.mu.Unlock()
	}()
	out.line("", map[string]any{"question": question, "id": id})
	select {
	case a := <-heard:
		return []byte(a.Answer), a.OK
	case <-ctx.Done():
	case <-time.After(waitAnswer):
	}
	return nil, false
}

func (s *server) answer(w http.ResponseWriter, r *http.Request) {
	var a answer
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<16)).Decode(&a); err != nil {
		http.Error(w, "not an answer", http.StatusBadRequest)
		return
	}
	s.mu.Lock()
	heard := s.questions[a.ID]
	s.mu.Unlock()
	if heard == nil {
		http.Error(w, "no such question", http.StatusNotFound)
		return
	}
	select {
	case heard <- a:
	default:
	}
	reply(w, struct{}{})
}

func (s *server) keep(w http.ResponseWriter, r *http.Request) {
	reply(w, struct {
		Error *failure `json:"error,omitempty"`
	}{failed(s.service.Keep(r.Context()))})
}

func (s *server) undo(w http.ResponseWriter, r *http.Request) {
	id, _ := strconv.Atoi(r.URL.Query().Get("id"))
	replace := r.URL.Query().Get("replace") == "true"
	reply(w, struct {
		Error *failure `json:"error,omitempty"`
	}{failed(s.service.Undo(r.Context(), id, replace))})
}

func (s *server) history(w http.ResponseWriter, r *http.Request) {
	entries, pending, err := s.service.History(r.Context())
	type entry struct {
		ID       int    `json:"id"`
		Time     string `json:"time"`
		User     string `json:"user"`
		Title    string `json:"title"`
		Undoable bool   `json:"undoable"`
	}
	out := struct {
		Entries []entry        `json:"entries"`
		Pending *pendingChange `json:"pending,omitempty"`
		Error   *failure       `json:"error,omitempty"`
	}{Entries: []entry{}, Error: failed(err)}
	for _, e := range entries {
		out.Entries = append(out.Entries, entry{e.ID, e.Time.Local().Format("2 Jan 15:04"), e.User, e.Title, e.Undo != nil && !e.Undone})
	}
	out.Pending = pendingOf(pending)
	reply(w, out)
}

// command writes changes not applied yet as the system-config commands that make them:
// the page shows them beside Apply, to copy into a script.
func (s *server) command(w http.ResponseWriter, r *http.Request) {
	var asked struct {
		Area string `json:"area"`
		// Held are the values set, by section and record: "section/key".
		Held map[string]settings.Values `json:"held"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&asked); err != nil {
		http.Error(w, "unreadable", http.StatusBadRequest)
		return
	}
	a, err := s.service.Read(r.Context(), asked.Area)
	var lines []string
	if err == nil {
		for _, sec := range a.Sections {
			for _, rec := range sec.Records {
				if held := asked.Held[sec.ID+"/"+rec.Key]; len(held) > 0 {
					lines = append(lines, settings.Command(a.ID, sec, rec.Key, held))
				}
			}
		}
	}
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(map[string]string{"text": strings.Join(lines, "\n")})
}
