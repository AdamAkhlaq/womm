package githubtest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

type repository struct {
	id   int64
	name string
	old  []string
	// commits holds the statuses of each commit, the newest first.
	commits map[string][]Status
}

// Status is a commit status. The server gives the next ID to one that has none.
type Status struct {
	ID          int64  `json:"id"`
	State       string `json:"state"`
	Context     string `json:"context"`
	Description string `json:"description"`
	// Creator is null in an answer if it is nil.
	Creator *User `json:"creator"`
}

// User is an account.
type User struct {
	Login string `json:"login"`
	ID    int64  `json:"id"`
}

// AddRepository adds a repository with its id and its name, such as "octo/app", and
// the names that it had before. As on GitHub, letter case does not count when it is
// asked for, and a GET with an old name is sent on to the address with the id.
func (s *Server) AddRepository(id int64, name string, old ...string) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	s.repositories = append(s.repositories, repository{id, name, old, map[string][]Status{}})
}

// AddCommit adds a commit, by its full hash, to the repository with an id. Its statuses
// are given in the order in which they were posted, and more can be added later. A
// commit that was not added is answered with 404, which is a guess.
func (s *Server) AddCommit(id int64, commit string, statuses ...Status) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	at := slices.IndexFunc(s.repositories, func(each repository) bool { return each.id == id })
	if at < 0 {
		panic(fmt.Sprintf("there is no repository with the id %d", id))
	}

	all := s.repositories[at].commits[commit]

	for _, status := range statuses {
		if status.ID == 0 {
			s.lastID++
			status.ID = s.lastID
		}

		all = slices.Insert(all, 0, status)
	}

	s.repositories[at].commits[commit] = all
}

// known answers from what the server was given. The caller holds the mutex.
func (s *Server) known(method string, asked *url.URL) http.HandlerFunc {
	missing := Answer(http.StatusNotFound, `{"message": "Not Found"}`)
	if method != http.MethodGet {
		return missing
	}

	for _, each := range s.repositories {
		address := fmt.Sprintf("/repositories/%d", each.id)

		if rest, ok := within(asked.Path, address); ok {
			return each.answer(rest, asked.Query(), s.Address+address, missing)
		}

		if rest, ok := within(asked.Path, "/repos/"+each.name); ok {
			return each.answer(rest, asked.Query(), s.Address+address, missing)
		}
	}

	// A name that another repository has by now leads to that one.
	for _, each := range s.repositories {
		for _, old := range each.old {
			if rest, ok := within(asked.Path, "/repos/"+old); ok {
				moved := *asked
				moved.Path = fmt.Sprintf("/repositories/%d%s", each.id, rest)

				return Answer(http.StatusMovedPermanently, `{"message": "Moved Permanently"}`, "Location", s.Address+moved.String())
			}
		}
	}

	return missing
}

// within returns what follows the start of a path, whose letter case does not count.
func within(path, start string) (rest string, ok bool) {
	if len(path) < len(start) || !strings.EqualFold(path[:len(start)], start) {
		return "", false
	}

	rest = path[len(start):]

	return rest, rest == "" || rest[0] == '/'
}

func (r *repository) answer(path string, query url.Values, address string, missing http.HandlerFunc) http.HandlerFunc {
	if path == "" {
		return Answer(http.StatusOK, fmt.Sprintf(`{"id": %d, "name": "another field", "full_name": %q}`, r.id, r.name))
	}

	commit, isStatuses := strings.CutSuffix(strings.TrimPrefix(path, "/commits/"), "/statuses")

	if statuses, found := r.commits[commit]; found && isStatuses {
		return page(statuses, query, address+path)
	}

	return missing
}

// page answers with one page of a list. As on GitHub, a page has 30 items, or up to 100
// if the request asks for that, and the header Link names the other pages.
func page[Item any](items []Item, query url.Values, address string) http.HandlerFunc {
	size, number := 30, 1
	if asked, err := strconv.Atoi(query.Get("per_page")); err == nil {
		size = min(max(asked, 1), 100)
	}

	if asked, err := strconv.Atoi(query.Get("page")); err == nil {
		number = max(asked, 1)
	}

	last := max((len(items)+size-1)/size, 1)
	start := min((number-1)*size, len(items))

	content, err := json.Marshal(append([]Item{}, items[start:min(start+size, len(items))]...))
	if err != nil {
		panic(err)
	}

	var links []string

	link := func(name string, number int) {
		links = append(links, fmt.Sprintf(`<%s?per_page=%d&page=%d>; rel=%q`, address, size, number, name))
	}

	if number > 1 {
		link("prev", number-1)
		link("first", 1)
	}

	if number < last {
		link("next", number+1)
		link("last", last)
	}

	if len(links) == 0 {
		return Answer(http.StatusOK, string(content))
	}

	return Answer(http.StatusOK, string(content), "Link", strings.Join(links, ", "))
}
