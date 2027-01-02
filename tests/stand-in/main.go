// Command stand-in answers in place of GitHub, for the answers that the real
// GitHub does not give when a test wants them. It is test code and no part of
// the product.
//
// It knows one organization with one runner group and one runner, which has
// the id 1 and the name of the last registration. Its arguments are how it
// answers a registration, the state of the runner, and the file of the record.
// A busy runner has a job. A just-busy one got its job a moment ago, so GitHub
// does not say so yet but refuses to remove it. An unlisted runner is missing in
// the list, and GitHub knows it by its id. A forgotten one is gone, but the list
// still shows it with a job. An out-of-reach runner exists, but GitHub answers "not
// found" to every question about the runners. A request to the path /state/<state>
// changes the state. The stand-in
// keeps a copy of the record as it was when a registration came in, and the
// time of the last removal as the time of the file "removed" next to the record.
// It prints its address and answers until it is ended.
package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// standIn holds how it answers, and the runner that it lists.
type standIn struct {
	registration string // "good", "no-answer", "failure" or "empty"
	state        string // "busy", "just-busy", "idle", "unlisted", "forgotten" or "out-of-reach"
	recordFile   string
	runnerName   string
}

// main starts to listen and prints the address.
func main() {
	if len(os.Args) != 4 {
		fmt.Fprintln(os.Stderr, "usage: stand-in good | no-answer | failure | empty  busy | just-busy | idle | unlisted | forgotten | out-of-reach  <file of the record>")
		os.Exit(1)
	}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	fmt.Printf("http://%s/\n", listener.Addr())
	s := &standIn{registration: os.Args[1], state: os.Args[2], recordFile: os.Args[3]}
	fmt.Fprintln(os.Stderr, http.Serve(listener, s))
}

// ServeHTTP answers the requests of the registration.
func (s *standIn) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case strings.HasSuffix(r.URL.Path, "/runner-groups"):
		answer(w, http.StatusOK, map[string]any{"total_count": 1, "runner_groups": []any{map[string]any{"id": 1, "name": "Default"}}})
	case strings.HasSuffix(r.URL.Path, "/generate-jitconfig"):
		s.register(w, r)
	case strings.HasPrefix(r.URL.Path, "/state/"):
		s.state = filepath.Base(r.URL.Path)
	case s.state == "out-of-reach":
		answer(w, http.StatusNotFound, map[string]any{"message": "Not Found"})
	case r.Method == http.MethodDelete && s.state == "just-busy":
		answer(w, http.StatusUnprocessableEntity, map[string]any{"message": "the runner is running a job"})
	case r.Method == http.MethodDelete:
		s.runnerName = ""
		if err := os.WriteFile(filepath.Join(filepath.Dir(s.recordFile), "removed"), nil, 0o600); err != nil {
			panic(err)
		}
		w.WriteHeader(http.StatusNoContent)
	case strings.HasSuffix(r.URL.Path, "/runners/1") && s.runnerName != "" && s.state != "forgotten":
		answer(w, http.StatusOK, s.runner())
	case !strings.HasSuffix(r.URL.Path, "/runners"):
		answer(w, http.StatusNotFound, map[string]any{"message": "Not Found"})
	default:
		answer(w, http.StatusOK, map[string]any{"runners": s.runners()})
	}
}

// register answers a registration. The runner is listed from then on, also
// when the answer does not say so.
func (s *standIn) register(w http.ResponseWriter, r *http.Request) {
	var request struct{ Name string }
	if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
		panic(err)
	}
	record, err := os.ReadFile(s.recordFile)
	if err != nil {
		record = nil // the record is not there yet, and the copy is empty
	}
	if err := os.WriteFile(s.recordFile+".at-registration", record, 0o600); err != nil {
		panic(err)
	}
	s.runnerName = request.Name
	switch s.registration {
	case "no-answer":
		panic(http.ErrAbortHandler)
	case "failure":
		answer(w, http.StatusBadGateway, map[string]any{"message": "a failure of the server"})
	case "empty":
		answer(w, http.StatusCreated, map[string]any{})
	default:
		answer(w, http.StatusCreated, map[string]any{"runner": s.runner(), "encoded_jit_config": "only-in-the-registration"})
	}
}

// runners lists the one runner, when there is one.
func (s *standIn) runners() []any {
	if s.runnerName == "" || s.state == "unlisted" {
		return []any{}
	}
	return []any{s.runner()}
}

// runner gives the one runner.
func (s *standIn) runner() map[string]any {
	return map[string]any{"id": 1, "name": s.runnerName, "status": "online", "busy": s.state == "busy" || s.state == "forgotten"}
}

// answer sends an answer as JSON.
func answer(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(value); err != nil {
		panic(err)
	}
}
