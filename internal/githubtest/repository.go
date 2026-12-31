package githubtest

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

type repository struct {
	id   int64
	name string
	old  []string
	// commits holds the statuses of each commit, the newest first.
	commits map[string][]Status
	// pulls has the newest first.
	pulls []PullRequest
	// comments holds those of each pull request, the oldest first.
	comments map[int64][]Comment
}

// Comment is a comment on a pull request. The server gives the next ID to one that has
// none.
type Comment struct {
	ID   int64  `json:"id"`
	Body string `json:"body"`
	// User is null in an answer if it is nil, as for an account that is gone.
	User *User `json:"user"`
}

// PullRequest is a pull request into the repository to which it is added.
type PullRequest struct {
	Number int64
	// Commit is its head, and Fork the id of the repository that the head is in, or zero
	// if that is gone.
	Commit string
	Fork   int64
	Closed bool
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

	s.repositories = append(s.repositories, repository{id, name, old, map[string][]Status{}, nil, map[int64][]Comment{}})
}

// AddCommit adds a commit, by its full hash, to the repository with an id. Its statuses
// are given in the order in which they were posted, and more can be added later. A
// commit that was not added is answered with 404, which is a guess.
func (s *Server) AddCommit(id int64, commit string, statuses ...Status) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	in := s.find(id)
	all := in.commits[commit]

	for _, status := range statuses {
		if status.ID == 0 {
			s.lastID++
			status.ID = s.lastID
		}

		all = slices.Insert(all, 0, status)
	}

	in.commits[commit] = all
}

// AddPullRequests adds pull requests to the repository with an id, in the order in which
// they were opened.
func (s *Server) AddPullRequests(id int64, pulls ...PullRequest) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	in := s.find(id)
	for _, pull := range pulls {
		in.pulls = slices.Insert(in.pulls, 0, pull)
	}
}

// AddComments adds comments to a pull request of the repository with an id. Their ids
// have to rise.
func (s *Server) AddComments(id, number int64, comments ...Comment) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	in := s.find(id)

	for _, comment := range comments {
		s.lastID = max(s.lastID+1, comment.ID)
		comment.ID = cmp.Or(comment.ID, s.lastID)
		in.comments[number] = append(in.comments[number], comment)
	}
}

// Comments returns the comments of a pull request, the oldest first.
func (s *Server) Comments(id, number int64) []Comment {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	return slices.Clone(s.find(id).comments[number])
}

// DeleteComments deletes all comments of a pull request.
func (s *Server) DeleteComments(id, number int64) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	delete(s.find(id).comments, number)
}

// IgnoreState makes the server list pull requests of every state, whatever the request
// asks for.
func (s *Server) IgnoreState() {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	s.ignoreState = true
}

func (s *Server) find(id int64) *repository {
	at := slices.IndexFunc(s.repositories, func(each repository) bool { return each.id == id })
	if at < 0 {
		panic(fmt.Sprintf("there is no repository with the id %d", id))
	}

	return &s.repositories[at]
}

// SetAccount sets the account that every token belongs to.
func (s *Server) SetAccount(account User) {
	s.mutex.Lock()
	defer s.mutex.Unlock()

	s.account = &account
}

// known answers from what the server was given. The caller holds the mutex.
func (s *Server) known(method string, asked *url.URL, body string) http.HandlerFunc {
	missing := Answer(http.StatusNotFound, `{"message": "Not Found"}`)

	switch {
	case s.account != nil && method == http.MethodGet && asked.Path == "/user":
		return inJSON(http.StatusOK, s.account)
	case s.account != nil && method != http.MethodGet:
		return s.write(method, asked.Path, body, missing)
	case method != http.MethodGet:
		return missing
	}

	query := asked.Query()
	if s.ignoreState {
		query.Set("state", "all")
	}

	for _, each := range s.repositories {
		address := fmt.Sprintf("/repositories/%d", each.id)

		if rest, ok := within(asked.Path, address); ok {
			return each.answer(rest, query, s.Address+address, missing)
		}

		if rest, ok := within(asked.Path, "/repos/"+each.name); ok {
			return each.answer(rest, query, s.Address+address, missing)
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

// write adds a status, or adds or changes a comment. That an old name is answered with
// 404, and all that is said about refusals below, are guesses.
func (s *Server) write(method, path, body string, missing http.HandlerFunc) http.HandlerFunc {
	for at := range s.repositories {
		in := &s.repositories[at]

		rest, _ := within(path, "/repos/"+in.name)

		if commit, ok := strings.CutPrefix(rest, "/statuses/"); ok && method == http.MethodPost {
			return s.post(in, commit, body)
		}

		if number, ok := in.pullRequest(rest); ok && method == http.MethodPost {
			return s.comment(in, number, -1, body)
		}

		id, ok := strings.CutPrefix(rest, "/issues/comments/")
		if !ok || method != http.MethodPatch {
			continue
		}

		for number, comments := range in.comments {
			if at := slices.IndexFunc(comments, func(one Comment) bool { return strconv.FormatInt(one.ID, 10) == id }); at >= 0 {
				return s.comment(in, number, at, body)
			}
		}
	}

	return missing
}

func refuse(why string) http.HandlerFunc {
	return inJSON(http.StatusUnprocessableEntity, map[string]any{"message": "Validation Failed", "errors": []any{map[string]string{"code": "custom", "message": why}}})
}

// decode reports whether a body has only the fields that it may have.
func decode(body string, into any) bool {
	decoder := json.NewDecoder(strings.NewReader(body))
	decoder.DisallowUnknownFields()

	return decoder.Decode(into) == nil
}

// post adds a status.
func (s *Server) post(in *repository, commit, body string) http.HandlerFunc {
	var posted Status

	all, found := in.commits[commit]
	same := func(one Status) bool { return strings.EqualFold(one.Context, posted.Context) }

	switch ok := decode(body, &posted); {
	case !ok || !slices.Contains([]string{"error", "failure", "pending", "success"}, posted.State):
		return refuse("this is no status")
	case !found:
		return refuse("No commit found for SHA: " + commit)
	case utf8.RuneCountInString(posted.Description) > 140:
		return refuse("description is too long (maximum is 140 characters)")
	case len(slices.DeleteFunc(slices.Clone(all), func(one Status) bool { return !same(one) })) >= 1000:
		return refuse("This SHA and context has reached the maximum number of statuses.")
	}

	s.lastID++
	posted.ID, posted.Creator = s.lastID, s.account
	in.commits[commit] = slices.Insert(all, 0, posted)

	return inJSON(http.StatusCreated, posted)
}

// comment changes the comment at a place in the list of a pull request, or adds one if
// the place is negative. As on GitHub, an account that may write to a repository may
// change the comments of others there.
func (s *Server) comment(in *repository, number int64, at int, body string) http.HandlerFunc {
	var sent struct {
		Body string `json:"body"`
	}

	switch ok := decode(body, &sent); {
	case !ok || sent.Body == "":
		return refuse("this is no comment")
	case utf8.RuneCountInString(sent.Body) > 65536:
		return refuse("body is too long (maximum is 65536 characters)")
	case at >= 0:
		in.comments[number][at].Body = sent.Body

		return inJSON(http.StatusOK, in.comments[number][at])
	}

	s.lastID++
	comment := Comment{s.lastID, sent.Body, s.account}
	in.comments[number] = append(in.comments[number], comment)

	return inJSON(http.StatusCreated, comment)
}

func inJSON(status int, content any) http.HandlerFunc {
	text, err := json.Marshal(content)
	if err != nil {
		panic(err)
	}

	return Answer(status, string(text))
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

	if path == "/pulls" {
		return page(r.list(query.Get("state")), query, address+path)
	}

	if number, ok := r.pullRequest(path); ok {
		return page(r.comments[number], query, address+path)
	}

	commit, isStatuses := strings.CutSuffix(strings.TrimPrefix(path, "/commits/"), "/statuses")

	if statuses, found := r.commits[commit]; found && isStatuses {
		return page(statuses, query, address+path)
	}

	return missing
}

// pullRequest returns the number of the pull request whose comments a path stands for.
func (r *repository) pullRequest(path string) (number int64, ok bool) {
	at := slices.IndexFunc(r.pulls, func(one PullRequest) bool { return path == fmt.Sprintf("/issues/%d/comments", one.Number) })
	if at < 0 {
		return 0, false
	}

	return r.pulls[at].Number, true
}

// list returns the pull requests with a state as in an answer. As on GitHub, only the
// open ones are listed unless the request asks for others.
func (r *repository) list(state string) []any {
	type object = map[string]any

	var listed []any

	for _, pull := range r.pulls {
		is := "open"
		if pull.Closed {
			is = "closed"
		}

		if state != "all" && is != cmp.Or(state, "open") {
			continue
		}

		var fork any
		if pull.Fork != 0 {
			fork = object{"id": pull.Fork}
		}

		listed = append(listed, object{
			"number": pull.Number, "state": is,
			"head": object{"sha": pull.Commit, "repo": fork}, "base": object{"repo": object{"id": r.id}},
		})
	}

	return listed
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
