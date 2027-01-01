package github

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/githubtest"
)

func TestRepository(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		name, owner, repository string
		asked                   []string
	}{
		{"its name", "octo", "app", []string{"/repos/octo/app"}},
		{"other letter case", "Octo", "APP", []string{"/repos/Octo/APP"}},
		{"an old name", "octo", "old", []string{"/repos/octo/old", "/repositories/1296269"}},
		{"an old owner", "cat", "app", []string{"/repos/cat/app", "/repositories/1296269"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server := githubtest.New(t)
			server.AddRepository(1, "octo/other")
			server.AddRepository(1296269, "octo/app", "octo/old", "cat/app")
			client, _ := testClient(t, server.Address)

			known, err := client.Repository(t.Context(), Repository{Owner: test.owner, Name: test.repository, Source: FromOrigin})
			if want := (KnownRepository{Repository{"octo", "app", FromOrigin}, 1296269, PushNotSaid, false}); err != nil || known != want {
				t.Errorf("%+v, %v, want %+v", known, err, want)
			}

			var asked []string

			for _, request := range server.Requests() {
				asked = append(asked, request.Path)

				if request.Method != http.MethodGet || request.Header.Get("Authorization") != "Bearer "+madeUp {
					t.Errorf("the request to %s is not a GET with the token", request.Path)
				}
			}

			if !slices.Equal(asked, test.asked) {
				t.Errorf("asked %q, want %q", asked, test.asked)
			}
		})
	}
}

func TestRepositoryFailures(t *testing.T) {
	t.Parallel()

	const noName = "the answer has no id and name of a repository) (HTTP status 200)"

	for _, test := range []struct {
		name   string
		answer http.HandlerFunc
		reason Reason
		says   string
	}{
		{"not found", githubtest.Answer(404, ""), NotFound, `could not look up the repository octo/app, named by WOMM_REPO, on GitHub: GitHub cannot find this, or the token may not see it (HTTP status 404). Check the name, and that the account of the token from WOMM_GITHUB_TOKEN may see the repository`},
		{"not allowed", githubtest.Answer(403, ""), NotAllowed, "could not look up the repository octo/app, named by WOMM_REPO, on GitHub: GitHub does not allow this with the token from WOMM_GITHUB_TOKEN (HTTP status 403). Check that the token may read the metadata of this repository, and whether its organisation has to approve the token first"},
		{"redirect to another server", githubtest.Answer(301, "", "Location", "http://127.0.0.1:1/repositories/1"), BadAnswer, "sent womm on to another place"},
		{"an id that is a text", githubtest.Answer(200, `{"id": "1", "full_name": "octo/app"}`), BadAnswer, "not what womm expects"},
		{"no id", githubtest.Answer(200, `{"full_name": "octo/app"}`), BadAnswer, noName},
		{"an id below zero", githubtest.Answer(200, `{"id": -1, "full_name": "octo/app"}`), BadAnswer, noName},
		{"no name", githubtest.Answer(200, `{"id": 1, "name": "app"}`), BadAnswer, noName},
		{"a name without an owner", githubtest.Answer(200, `{"id": 1, "full_name": "app"}`), BadAnswer, noName},
		{"a name with more", githubtest.Answer(200, `{"id": 1, "full_name": "octo/app/pulls"}`), BadAnswer, noName},
		{"a name with a control character", githubtest.Answer(200, `{"id": 1, "full_name": "octo/a\u001bpp"}`), BadAnswer, noName},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Parallel()

			server := githubtest.New(t)
			server.Handle(http.MethodGet, "/repos/octo/app", test.answer)
			client, _ := testClient(t, server.Address)

			known, err := client.Repository(t.Context(), Repository{"octo", "app", FromEnvironment})
			assertFailure(t, err, test.reason, test.says)

			if known != (KnownRepository{}) {
				t.Errorf("%+v comes with the error", known)
			}

			if advice := strings.Contains(err.Error(), "Check the name"); advice != (test.reason == NotFound) {
				t.Errorf("%v: advice about the name: %t", err, advice)
			}
		})
	}
}

// A name goes into the path of a request, so nothing else may.
func TestRepositoryIsNoName(t *testing.T) {
	t.Parallel()

	server := githubtest.New(t)
	client, _ := testClient(t, server.Address)

	for _, named := range []Repository{{}, {Owner: "octo"}, {Owner: "octo", Name: ".."}, {Owner: "octo", Name: "app/pulls"}, {Owner: "octo", Name: "app?a=b"}} {
		if _, err := client.Repository(t.Context(), named); err == nil || !strings.Contains(err.Error(), "This is a fault in womm") {
			t.Errorf("%q: %v, want a fault in womm", named, err)
		}
	}

	if requests := server.Requests(); len(requests) != 0 {
		t.Errorf("%d requests for what is no name", len(requests))
	}
}

func TestPush(t *testing.T) {
	t.Parallel()

	for more, want := range map[string]KnownRepository{
		`"permissions": {"push": true}`:                    {Push: PushAllowed},
		`"permissions": {"push": false}, "archived": true`: {Push: PushDenied, Archived: true},
		`"permissions": {"admin": true}`:                   {},
		`"permissions": null, "archived": false`:           {},
	} {
		server := githubtest.New(t)
		server.Handle(http.MethodGet, "/repos/octo/app", githubtest.Answer(http.StatusOK, `{"id": 7, "full_name": "octo/app", `+more+`}`))
		client, _ := testClient(t, server.Address)

		got, err := client.Repository(t.Context(), testRepository.Repository)
		if want.ID, want.Repository = 7, testRepository.Repository; err != nil || got != want {
			t.Errorf("%s: %+v, %v, want %+v", more, got, err, want)
		}
	}
}
