// Package githubtest is a stand-in for the GitHub API on this machine, for tests. What
// it knows about GitHub is womm's reading of the documentation, and proves nothing
// about the real one.
package githubtest

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
)

// Request is a request that a Server got.
type Request struct {
	Method, Path string
	Header       http.Header
	Body         string
}

// Server records every request and gives the answers that a test chose for it. To the
// others it answers from the repositories that it was given.
type Server struct {
	// Address is where the server listens, such as http://127.0.0.1:40123.
	Address string

	mutex        sync.Mutex
	answers      map[string][]http.HandlerFunc
	requests     []Request
	repositories []repository
	lastID       int64
	ignoreState  bool
	account      *User
}

// New starts a server that knows no path yet. It stops when the test ends.
func New(tb testing.TB) *Server {
	tb.Helper()

	server := &Server{answers: map[string][]http.HandlerFunc{}}
	listener := httptest.NewServer(server)
	tb.Cleanup(listener.Close)

	server.Address = listener.URL

	return server
}

// Handle sets the answers for one method and path, one for each request in turn. The
// last one stays.
func (s *Server) Handle(method, path string, answers ...http.HandlerFunc) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	s.answers[method+" "+path] = answers
}

// Requests returns every request so far, in order.
func (s *Server) Requests() []Request {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	return slices.Clone(s.requests)
}

// ServeHTTP is for the server itself.
func (s *Server) ServeHTTP(writer http.ResponseWriter, request *http.Request) {
	body, err := io.ReadAll(request.Body)
	if err != nil {
		panic(http.ErrAbortHandler)
	}

	request.Body = io.NopCloser(bytes.NewReader(body))
	s.next(request, string(body))(writer, request)
}

func (s *Server) next(request *http.Request, body string) http.HandlerFunc {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	s.requests = append(s.requests, Request{request.Method, request.URL.RequestURI(), request.Header.Clone(), body})

	key := request.Method + " " + request.URL.Path
	answers := s.answers[key]

	switch len(answers) {
	case 0:
		return s.known(request.Method, request.URL, body)
	case 1:
	default:
		s.answers[key] = answers[1:]
	}

	return answers[0]
}

// Answer answers with a status, a body and headers, each header as its name and then
// its value.
func Answer(status int, body string, header ...string) http.HandlerFunc {
	return func(writer http.ResponseWriter, _ *http.Request) {
		for pair := range slices.Chunk(header, 2) {
			writer.Header().Set(pair[0], pair[1])
		}

		writer.WriteHeader(status)
		_, _ = io.WriteString(writer, body)
	}
}

// Known answers as the server does by itself. It is for a test that has other plans for
// only some of the requests with a method and path.
func (s *Server) Known(writer http.ResponseWriter, request *http.Request) {
	s.carryOut(request)(writer, request)
}

// Lost carries a request out and then gives another answer, such as Gone.
func (s *Server) Lost(answer http.HandlerFunc) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		s.carryOut(request)
		answer(writer, request)
	}
}

func (s *Server) carryOut(request *http.Request) http.HandlerFunc {
	body, _ := io.ReadAll(request.Body) // It is in memory.

	s.mutex.Lock()
	defer s.mutex.Unlock()

	return s.known(request.Method, request.URL, string(body))
}

// Gone ends the connection without an answer.
func Gone(http.ResponseWriter, *http.Request) {
	panic(http.ErrAbortHandler)
}

// Cut sends the start of an answer and ends the connection.
func Cut(start string) http.HandlerFunc {
	return func(writer http.ResponseWriter, _ *http.Request) {
		writer.Header().Set("Content-Length", "1000000")
		_, _ = io.WriteString(writer, start)
		_ = http.NewResponseController(writer).Flush()

		panic(http.ErrAbortHandler)
	}
}

// Hang gives no answer until the client has gone.
func Hang(_ http.ResponseWriter, request *http.Request) {
	<-request.Context().Done()
}

// Endless sends one text again and again until the client has gone.
func Endless(text string) http.HandlerFunc {
	return func(writer http.ResponseWriter, _ *http.Request) {
		for {
			if _, err := io.WriteString(writer, text); err != nil {
				return
			}
		}
	}
}
