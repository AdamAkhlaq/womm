package githubtest

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
)

type repository struct {
	id   int64
	name string
	old  []string
}

// AddRepository adds a repository with its id and its name, such as "octo/app", and
// the names that it had before. As on GitHub, letter case does not count when it is
// asked for, and a GET with an old name is sent on to the address with the id.
func (s *Server) AddRepository(id int64, name string, old ...string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	s.repositories = append(s.repositories, repository{id, name, old})
}

// known answers from what the server was given. The caller holds the mutex.
func (s *Server) known(method, path string) http.HandlerFunc {
	missing := Answer(http.StatusNotFound, `{"message": "Not Found"}`)
	if method != http.MethodGet {
		return missing
	}

	name := strings.TrimPrefix(path, "/repos/")

	for _, each := range s.repositories {
		if path == fmt.Sprintf("/repositories/%d", each.id) || strings.EqualFold(name, each.name) {
			return Answer(http.StatusOK, fmt.Sprintf(`{"id": %d, "name": "another field", "full_name": %q}`, each.id, each.name))
		}
	}

	// A name that another repository has by now leads to that one.
	for _, each := range s.repositories {
		if slices.ContainsFunc(each.old, func(old string) bool { return strings.EqualFold(name, old) }) {
			return Answer(http.StatusMovedPermanently, `{"message": "Moved Permanently"}`, "Location", fmt.Sprintf("%s/repositories/%d", s.Address, each.id))
		}
	}

	return missing
}
