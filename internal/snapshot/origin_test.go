package snapshot

import (
	"net"
	"net/http"
	"net/http/cgi" //nolint:gosec // Only versions of Go before 1.6.3 have the flaw.
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/gittest"
)

const (
	// noProxy keeps requests to the test's own server from a proxy.
	noProxy = "NO_PROXY=127.0.0.1"
	// wantedHeader is what the server asks for, for the name "me" and the
	// password "open".
	wantedHeader = "Basic bWU6b3Blbg=="
)

// withSilentOrigin returns a project that has fetched origin's main branch, and
// the address of a server that accepts connections and never answers.
func withSilentOrigin(t *testing.T) (project *gittest.Repo, address string, connections <-chan net.Conn) {
	t.Helper()

	listener, err := new(net.ListenConfig).Listen(t.Context(), "tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}

	accepted := make(chan net.Conn, 16)

	go func() {
		defer close(accepted)

		for {
			connection, err := listener.Accept()
			if err != nil {
				return
			}

			accepted <- connection
		}
	}()

	t.Cleanup(func() {
		_ = listener.Close()

		for connection := range accepted {
			_ = connection.Close()
		}
	})

	_, project = cloned(t)
	project.Git("config", "--global", "http.proxy", "")

	return project, listener.Addr().String(), accepted
}

// serve makes a repository available over HTTP to whoever sends the wanted
// header exactly once, and returns its address.
func serve(t *testing.T, repo *gittest.Repo) string {
	t.Helper()

	program, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}

	backend := &cgi.Handler{
		Path: program, Args: []string{"http-backend"},
		Env: append(repo.Environ(), "GIT_PROJECT_ROOT="+filepath.Dir(repo.Dir()), "GIT_HTTP_EXPORT_ALL=1"),
	}

	server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if !slices.Equal(request.Header.Values("Authorization"), []string{wantedHeader}) {
			writer.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			writer.WriteHeader(http.StatusUnauthorized)

			return
		}

		backend.ServeHTTP(writer, request)
	}))
	t.Cleanup(server.Close)

	return server.URL + "/" + filepath.Base(repo.Dir())
}

func TestFetchBaseReachesOriginAsProjectDoes(t *testing.T) {
	t.Parallel()

	const header = "Authorization: " + wantedHeader

	for name, configure := range map[string]func(project *gittest.Repo, address string) []string{
		"header": func(project *gittest.Repo, address string) []string {
			project.Git("config", "http."+address+".extraHeader", header)

			return nil
		},
		"header for all projects": func(project *gittest.Repo, _ string) []string {
			project.Git("config", "--global", "http.extraHeader", header)

			return nil
		},
		"header in the environment": func(project *gittest.Repo, _ string) []string {
			project.Git("config", "http.userAgent", "test")

			return []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.extraHeader", "GIT_CONFIG_VALUE_0=" + header}
		},
		"header in a file for some projects": func(project *gittest.Repo, _ string) []string {
			included := filepath.Join(filepath.Dir(project.Dir()), "included")
			project.Git("config", "--file", included, "http.extraHeader", header)
			project.Git("config", "--global", "includeIf.gitdir:"+project.Dir()+"/.git.path", included)

			return nil
		},
		"header in the settings of one worktree": func(project *gittest.Repo, _ string) []string {
			project.Git("config", "extensions.worktreeConfig", "true")
			project.Git("config", "--worktree", "http.extraHeader", header)

			return nil
		},
		"credential helper": func(project *gittest.Repo, _ string) []string {
			// It answers only when git tells it the path, which the included file asks
			// for by a name without a value.
			project.Write(".git/helper", "#!/bin/sh\nwhile read -r line; do case $line in path=*) printf 'username=me\\npassword=open\\n';; esac; done\n")
			project.Git("config", "credential.helper", "!sh .git/helper")
			project.Write(".git/more", "[credential]\n\tuseHttpPath\n")
			project.Git("config", "include.path", "more")

			return nil
		},
		"other address": func(project *gittest.Repo, address string) []string {
			project.Git("config", "http.extraHeader", header)
			project.Git("config", "url."+address+".insteadOf", "work:project")
			project.Git("config", "remote.origin.url", "work:project")

			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			origin, project := cloned(t)
			address := serve(t, origin)
			next := addFile(origin, "next")

			project.Git("config", "remote.origin.url", address)

			environ := configure(project, address)
			assertFresh(t, prepared(t, project, t.TempDir(), append(environ, noProxy)...).opened(t), "main", next)
		})
	}
}

func TestFetchBaseReachesOriginThroughProgramsAndPathsOfProject(t *testing.T) {
	t.Parallel()

	for name, configure := range map[string]func(origin, project *gittest.Repo){
		"ssh command": func(origin, project *gittest.Repo) {
			// It is given the host and the command to run there.
			project.Write("ssh", "#!/bin/sh\neval \"$2\"\n")
			project.Git("config", "core.sshCommand", "sh ./ssh")
			project.Git("config", "ssh.variant", "simple")
			project.Git("config", "remote.origin.url", "ssh://host.invalid"+origin.Dir())
		},
		"relative address": func(origin, project *gittest.Repo) {
			if err := os.Symlink(origin.Dir(), filepath.Join(project.Dir(), "link")); err != nil {
				panic(err)
			}

			project.Git("config", "remote.origin.url", "./link")
		},
		"upload-pack": func(origin, project *gittest.Repo) {
			project.Write("upload-pack", "#!/bin/sh\nexec git upload-pack '"+origin.Dir()+"'\n")
			project.Git("config", "remote.origin.url", project.Dir())
			project.Git("config", "remote.origin.uploadpack", "sh ./upload-pack")
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			origin, project := cloned(t)
			next := addFile(origin, "next")
			configure(origin, project)
			assertFresh(t, opened(t, project), "main", next)
		})
	}
}

func TestFetchBaseCarriesOnlyWhatReachesOrigin(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	next := addFile(origin, "next")
	origin.Git("tag", "planted")

	carried := map[string]string{
		"core.gitproxy":                 "none for host.invalid",
		"core.sshcommand":               "false",
		"credential.helper":             "",
		"http.https://host.invalid.foo": "bar",
		"protocol.version":              "2",
		"remote.origin.proxy":           "",
		"remote.origin.proxyauthmethod": "basic",
		"remote.origin.serveroption":    "",
		"remote.origin.uploadpack":      "git-upload-pack",
		"remote.origin.vcs":             "",
		"ssh.variant":                   "simple",
		"url.host.invalid:.insteadof":   "elsewhere:",
	}
	left := map[string]string{
		"core.worktree":                    project.Dir(),
		"extensions.partialclone":          "origin",
		"remote.origin.fetch":              "+refs/heads/*:refs/planted/*",
		"remote.origin.partialclonefilter": "blob:none",
		"remote.origin.promisor":           "true",
		"remote.origin.tagopt":             "--tags",
		"remote.other.url":                 "host.invalid:project",
		"user.name":                        "someone",
	}

	for _, settings := range []map[string]string{carried, left} {
		for name, value := range settings {
			project.Git("config", name, value)
		}
	}

	// This one names another program to reach origin with, so it comes last.
	project.Git("config", "--unset", "remote.origin.vcs")

	store := opened(t, project)
	assertFresh(t, store, "main", next)

	if got := references(t, store); strings.Contains(got, "planted") {
		t.Errorf("the project's settings brought more references into the store: %s", got)
	}

	project.Git("config", "remote.origin.vcs", "")

	reaching, err := store.reachingOrigin(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	settings, err := listSettings(t.Context(), reaching)
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]string{}
	for _, setting := range settings {
		got[setting.Name] = setting.Value
	}

	for name, want := range carried {
		if value, found := got[name]; !found || value != want {
			t.Errorf("%s is %q in the store (found: %t), want %q", name, value, found, want)
		}
	}

	for name := range left {
		if value, found := got[name]; found {
			t.Errorf("%s was carried over, with the value %q", name, value)
		}
	}
}

func TestFetchBaseNeverAsks(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	last := origin.Git("rev-parse", "HEAD")
	marker := filepath.Join(t.TempDir(), "marker")
	program := script(t, "askpass", "echo ran >'"+marker+"'\necho open\n")

	project.Git("config", "core.askPass", program)
	project.Git("config", "credential.username", "me")

	store := prepared(t, project, t.TempDir(), noProxy, "SSH_ASKPASS="+program, "GIT_ASKPASS="+program).opened(t)

	project.Git("config", "remote.origin.url", serve(t, origin))
	assertStale(t, store, last)

	// An ssh that wants a password asks through this variable or on the terminal.
	project.Write("ssh", "#!/bin/sh\n\"$SSH_ASKPASS\" >/dev/null || (: </dev/tty) || exit 255\neval \"$2\"\n")
	project.Git("config", "core.sshCommand", "sh ./ssh")
	project.Git("config", "ssh.variant", "simple")
	project.Git("config", "remote.origin.url", "ssh://host.invalid"+origin.Dir())
	assertStale(t, store, last)

	assertMissing(t, marker, "git asked for a password")
}
