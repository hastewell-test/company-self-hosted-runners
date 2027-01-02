// Package control carries the commands of the person to the running runner
// system. The two talk over a socket that only the runner system itself reaches.
package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"
)

// Operation is what the commands act on.
type Operation interface {
	Stopping() bool
	Stop(force bool, tell func(string))
	Reset(name string, force bool, tell func(string)) error
}

// ErrStopping says that a stop has begun.
var ErrStopping = errors.New("the runner system is stopping; start it again when it has stopped")

// message is one line of an answer. An answer ends with the message that is done.
type message struct {
	Line  string `json:"line,omitempty"`
	Done  bool   `json:"done,omitempty"`
	Error string `json:"error,omitempty"`
}

// Serve answers the commands until ended is closed, and then lets the running
// answers finish.
func Serve(listener net.Listener, o Operation, ended <-chan struct{}) error {
	commands := http.NewServeMux()
	commands.HandleFunc("POST /ready", answer(func(*http.Request, func(string)) error {
		if o.Stopping() {
			return ErrStopping
		}
		return nil
	}))
	commands.HandleFunc("POST /stop", answer(func(r *http.Request, tell func(string)) error {
		o.Stop(r.FormValue("force") == "true", tell)
		return nil
	}))
	commands.HandleFunc("POST /reset", answer(func(r *http.Request, tell func(string)) error {
		return o.Reset(r.FormValue("name"), r.FormValue("force") == "true", tell)
	}))
	server := &http.Server{Handler: commands}
	failed := make(chan error, 1)
	go func() { failed <- server.Serve(listener) }()
	select {
	case err := <-failed:
		return err
	case <-ended:
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return server.Shutdown(ctx)
}

// answer makes the answer to one command. The command goes on when the person
// does not listen any more.
func answer(run func(r *http.Request, tell func(string)) error) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var mu sync.Mutex
		send := func(m message) {
			mu.Lock()
			defer mu.Unlock()
			json.NewEncoder(w).Encode(m)
			http.NewResponseController(w).Flush()
		}
		last := message{Done: true}
		if err := run(r, func(line string) { send(message{Line: line}) }); err != nil {
			last.Error = err.Error()
		}
		send(last)
	}
}

// Client sends the commands.
type Client struct {
	// Socket is the path of the socket.
	Socket string
	// Tell gets what the runner system says before the end of a command.
	Tell func(string)
}

// WaitUntilReady waits until the runner system answers. It fails when a stop has
// begun.
func (c Client) WaitUntilReady(ctx context.Context) error {
	for {
		err := c.send(ctx, "ready", nil)
		var noAnswer *url.Error
		if !errors.As(err, &noAnswer) || ctx.Err() != nil {
			return err
		}
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Stop returns when no job runs any more.
func (c Client) Stop(ctx context.Context, force bool) error {
	return c.send(ctx, "stop", url.Values{"force": {fmt.Sprint(force)}})
}

// Reset returns when the runner with the given name has a fresh place.
func (c Client) Reset(ctx context.Context, name string, force bool) error {
	return c.send(ctx, "reset", url.Values{"name": {name}, "force": {fmt.Sprint(force)}})
}

// send sends one command and reads its answer to the end.
func (c Client) send(ctx context.Context, command string, values url.Values) error {
	transport := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		return new(net.Dialer).DialContext(ctx, "unix", c.Socket)
	}}
	defer transport.CloseIdleConnections()
	// The name of the host has no meaning on this socket.
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://runner-system/"+command+"?"+values.Encode(), nil)
	if err != nil {
		return err
	}
	response, err := (&http.Client{Transport: transport}).Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	for lines := bufio.NewScanner(response.Body); lines.Scan(); {
		var m message
		if err := json.Unmarshal(lines.Bytes(), &m); err != nil {
			return err
		}
		switch {
		case m.Error != "":
			return errors.New(m.Error)
		case m.Done:
			return nil
		}
		c.Tell(m.Line)
	}
	return errors.New("the runner system ended before the command was done")
}
