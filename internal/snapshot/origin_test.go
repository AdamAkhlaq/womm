package snapshot

import (
	"errors"
	"fmt"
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
	"unicode"

	"github.com/AdamAkhlaq/womm/internal/git"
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
	set(project, "http.proxy", "")

	return project, listener.Addr().String(), accepted
}

// serve makes a repository available over HTTP to whoever sends the wanted
// header exactly once, and returns its address.
func serve(t *testing.T, repo *gittest.Repo) string {
	t.Helper()

	return serveIf(t, repo, func(writer http.ResponseWriter, request *http.Request) bool {
		allowed := slices.Equal(request.Header.Values("Authorization"), []string{wantedHeader})
		if !allowed {
			writer.Header().Set("WWW-Authenticate", `Basic realm="test"`)
			writer.WriteHeader(http.StatusUnauthorized)
		}

		return allowed
	})
}

// serveIf is serve with a check of the test's own, which answers every request
// that it does not allow.
func serveIf(t *testing.T, repo *gittest.Repo, allow func(http.ResponseWriter, *http.Request) bool) string {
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
		if allow(writer, request) {
			backend.ServeHTTP(writer, request)
		}
	}))
	t.Cleanup(server.Close)

	return server.URL + "/" + filepath.Base(repo.Dir())
}

// include makes the developer's configuration include a file on a condition.
func include(project *gittest.Repo, condition, content string) {
	name := "included-" + strings.Map(func(char rune) rune {
		if char == '/' || char == ':' || char == '*' {
			return '-'
		}

		return char
	}, condition)
	project.Write("../"+name, content)
	setGlobal(project, "includeIf."+condition+".path", filepath.Join(filepath.Dir(project.Dir()), name))
}

func TestFetchBaseReachesOriginAsProjectDoes(t *testing.T) {
	t.Parallel()

	const header = "Authorization: " + wantedHeader

	for name, configure := range map[string]func(project *gittest.Repo, address string) []string{
		"header": func(project *gittest.Repo, address string) []string {
			set(project, "http."+address+".extraHeader", header)

			return nil
		},
		"header for all projects": func(project *gittest.Repo, _ string) []string {
			setGlobal(project, "http.extraHeader", header)

			return nil
		},
		"header in the environment": func(project *gittest.Repo, _ string) []string {
			set(project, "http.userAgent", "test")

			return []string{"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=http.extraHeader", "GIT_CONFIG_VALUE_0=" + header}
		},
		"header given to git itself": func(*gittest.Repo, string) []string {
			return []string{"GIT_CONFIG_PARAMETERS='http.extraHeader=" + header + "'"}
		},
		"header in a file for some projects": func(project *gittest.Repo, _ string) []string {
			include(project, "gitdir:"+project.Dir()+"/.git", "[http]\n\textraHeader = \""+header+"\"\n")

			return nil
		},
		"header in a file for some addresses": func(project *gittest.Repo, _ string) []string {
			include(project, "hasconfig:remote.*.url:http://127.0.0.1:*/**", "[http]\n\textraHeader = \""+header+"\"\n")

			return nil
		},
		"credential helper after a file that clears it": func(project *gittest.Repo, _ string) []string {
			include(project, "gitdir:"+project.Dir()+"/.git", "[credential]\n\thelper =\n")
			setGlobal(project, "credential.helper", "!printf 'username=me\\npassword=open\\n'; :")

			return nil
		},
		"credential helper that reads the settings": func(project *gittest.Repo, _ string) []string {
			setGlobal(project, "credential.wommTest", "open")
			set(project, "credential.helper", `!echo username=me; echo "password=$(git config credential.wommTest)"; :`)

			return nil
		},
		"header in the settings of one worktree": func(project *gittest.Repo, _ string) []string {
			set(project, "extensions.worktreeConfig", "true")
			project.Git("config", "--worktree", "http.extraHeader", header)

			return nil
		},
		"credential helper": func(project *gittest.Repo, _ string) []string {
			// It answers only when git tells it the path, which the included file asks
			// for by a name without a value.
			project.Write(".git/helper", "#!/bin/sh\nwhile read -r line; do case $line in path=*) printf 'username=me\\npassword=open\\n';; esac; done\n")
			set(project, "credential.helper", "!sh .git/helper")
			project.Write(".git/more", "[credential]\n\tuseHttpPath\n")
			set(project, "include.path", "more")

			return nil
		},
		"other address": func(project *gittest.Repo, address string) []string {
			set(project, "http.extraHeader", header)
			set(project, "url."+address+".insteadOf", "work:project")
			set(project, "remote.origin.url", "work:project")

			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			origin, project := cloned(t)
			address := serve(t, origin)
			next := addFile(origin, "next")

			set(project, "remote.origin.url", address)

			environ := configure(project, address)
			assertFresh(t, prepared(t, project, t.TempDir(), append(environ, noProxy)...).ready(t), "main", next)
		})
	}
}

// The condition names the link by which the developer went to the project.
func TestFetchBaseReachesOriginFromLinkedFolder(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	link := filepath.Join(gittest.TempDir(t), "link")

	if err := os.Symlink(project.Dir(), link); err != nil {
		t.Fatal(err)
	}

	set(project, "remote.origin.url", serve(t, origin))
	include(project, "gitdir:"+link+"/.git", "[http]\n\textraHeader = \"Authorization: "+wantedHeader+"\"\n")

	next := addFile(origin, "next")

	run, err := prepare(t.Context(), append(project.Environ(), noProxy), t.TempDir(), link)
	if err != nil {
		t.Fatal(err)
	}

	assertFresh(t, run.opened(t), "main", next)
}

func TestFetchBaseReachesOriginThroughProgramsAndPathsOfProject(t *testing.T) {
	t.Parallel()

	for name, configure := range map[string]func(origin, project *gittest.Repo){
		"ssh command": func(origin, project *gittest.Repo) {
			// It is given the host and the command to run there.
			project.Write("ssh", "#!/bin/sh\neval \"$2\"\n")
			set(project, "core.sshCommand", "sh ./ssh")
			set(project, "ssh.variant", "simple")
			set(project, "remote.origin.url", "ssh://host.invalid"+origin.Dir())
		},
		"relative address": func(origin, project *gittest.Repo) {
			if err := os.Symlink(origin.Dir(), filepath.Join(project.Dir(), "link")); err != nil {
				panic(err)
			}

			set(project, "remote.origin.url", "./link")
		},
		"upload-pack": func(origin, project *gittest.Repo) {
			project.Write("upload-pack", "#!/bin/sh\nexec git upload-pack '"+origin.Dir()+"'\n")
			set(project, "remote.origin.url", project.Dir())
			set(project, "remote.origin.uploadpack", "sh ./upload-pack")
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
		"http.savecookies":                 "true",
		"http.https://a.b/.savecookies":    "true",
		"remote.origin.fetch":              "+refs/heads/*:refs/planted/*",
		"remote.origin.partialclonefilter": "blob:none",
		"remote.origin.promisor":           "true",
		"remote.origin.tagopt":             "--tags",
		"remote.other.url":                 "host.invalid:project",
		"user.name":                        "someone",
	}

	for _, settings := range []map[string]string{carried, left} {
		for name, value := range settings {
			set(project, name, value)
		}
	}

	// This one names another program to reach origin with, so it comes last.
	project.Git("config", "--unset", "remote.origin.vcs")

	store := opened(t, project)
	assertFresh(t, store, "main", next)

	if got := references(t, store); strings.Contains(got, "planted") {
		t.Errorf("the project's settings brought more references into the store: %s", got)
	}

	set(project, "remote.origin.vcs", "")

	way, err := store.wayToOrigin(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	got := map[string]string{}
	for _, one := range way.settings {
		got[one.name] = one.value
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
	last := tip(origin, "HEAD")
	marker := filepath.Join(t.TempDir(), "marker")
	program := script(t, "askpass", "echo ran >'"+marker+"'\necho open\n")

	set(project, "core.askPass", program)
	set(project, "credential.username", "me")

	store := prepared(t, project, t.TempDir(), noProxy, "SSH_ASKPASS="+program, "GIT_ASKPASS="+program).ready(t)

	set(project, "remote.origin.url", serve(t, origin))
	assertStale(t, store, last)

	// An ssh that wants a password asks through this variable or on the terminal.
	project.Write("ssh", "#!/bin/sh\n\"$SSH_ASKPASS\" >/dev/null || (: </dev/tty) || exit 255\neval \"$2\"\n")
	set(project, "core.sshCommand", "sh ./ssh")
	set(project, "ssh.variant", "simple")
	set(project, "remote.origin.url", "ssh://host.invalid"+origin.Dir())
	assertStale(t, store, last)

	assertMissing(t, marker, "git asked for a password")
}

func TestFetchBaseSendsWhatProjectSends(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)

	requests := make(chan string, 64)
	received := func() []string {
		var all []string
		for len(requests) > 0 {
			all = append(all, <-requests)
		}

		return all
	}

	address := serveIf(t, origin, func(_ http.ResponseWriter, request *http.Request) bool {
		requests <- fmt.Sprintf("%s %s %q %q", request.Method, request.URL, request.Header.Values("X-Test"), request.Header.Values("User-Agent"))

		return true
	})

	header := func(value string) string {
		return "[http]\n\textraHeader = \"X-Test: " + value + "\"\n\tuserAgent = " + value + "\n"
	}

	project.Checkout("work")
	set(project, "remote.origin.url", "test:project")
	setGlobal(project, "url."+address+".insteadOf", "test:project")
	include(project, "gitdir:"+project.Dir()+"/.git", header("folder"))
	include(project, "onbranch:main", header("wrong branch"))
	include(project, "onbranch:work", header("branch"))
	include(project, "hasconfig:remote.*.url:test:*", header("address"))
	setGlobal(project, "http.extraHeader", "X-Test: global")
	set(project, "http.extraHeader", "X-Test: project")

	next := addFile(origin, "next")
	assertFresh(t, prepared(t, project, t.TempDir(), noProxy).ready(t), "main", next)

	fetched := received()

	project.Git("-c", "http.proxy=", "fetch", "--quiet", "--no-tags", "origin", "main")

	sent := received()

	if !slices.Equal(fetched, sent) || len(sent) == 0 || !strings.Contains(sent[0], `["folder" "branch" "address" "global" "project"]`) {
		t.Errorf("FetchBase sent\n%s\nand git fetch in the project\n%s", strings.Join(fetched, "\n"), strings.Join(sent, "\n"))
	}
}

func TestFetchBaseKeepsNoCookies(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	address := serveIf(t, origin, func(writer http.ResponseWriter, _ *http.Request) bool {
		http.SetCookie(writer, &http.Cookie{Name: "test", Value: "planted", MaxAge: 3600}) //nolint:gosec // The test needs a cookie that is kept.

		return true
	})

	set(project, "remote.origin.url", address)
	set(project, "http.cookieFile", ".git/cookies")
	setGlobal(project, "http.saveCookies", "true")
	set(project, "http."+address+".saveCookies", "true")

	store := prepared(t, project, t.TempDir(), noProxy).ready(t)
	next := addFile(origin, "next")

	assertOnlyObjectTimesChange(t, project.Dir(), func() { assertFresh(t, store, "main", next) })

	project.Git("-c", "http.proxy=", "fetch", "--quiet", "origin")

	if !exists(filepath.Join(project.Dir(), ".git", "cookies")) {
		t.Error("git fetch in the project keeps no cookies either, so this test proves nothing")
	}
}

func TestReasonShowsNoSecrets(t *testing.T) {
	t.Parallel()

	const leaking = "SSHPASS=hunter2secret no-such-program -p hunter2secret"

	refusing := script(t, "ssh", `echo "ssh: $1: refused" >&2; exit 255`)

	for name, configure := range map[string]func(project *gittest.Repo, address string) []string{
		"ssh command in the environment": func(project *gittest.Repo, _ string) []string {
			set(project, "remote.origin.url", "ssh://host.invalid/project")

			return []string{"GIT_SSH_COMMAND=" + leaking}
		},
		"git proxy in the environment": func(project *gittest.Repo, _ string) []string {
			set(project, "remote.origin.url", "git://host.invalid/project")

			return []string{"GIT_PROXY_COMMAND=" + leaking}
		},
		"ssh program in the environment": func(project *gittest.Repo, _ string) []string {
			set(project, "remote.origin.url", "ssh://host.invalid/project")

			return []string{"GIT_SSH=/missing/hunter2secret with a space"}
		},
		"ssh command": func(project *gittest.Repo, _ string) []string {
			set(project, "core.sshCommand", leaking)
			set(project, "remote.origin.url", "ssh://host.invalid/project")

			return nil
		},
		"helper that is not sound": func(project *gittest.Repo, _ string) []string {
			set(project, "credential.helper", "!f() { echo password=hunter2secret; (; f")

			return nil
		},
		"long helper": func(project *gittest.Repo, _ string) []string {
			set(project, "credential.helper", "!f() { echo "+strings.Repeat("hunter2secret", 100)+"; (; f")

			return nil
		},
		"address": func(project *gittest.Repo, address string) []string {
			set(project, "remote.origin.url", strings.Replace(address, "http://", "http://me:hunter2secret@", 1)+"?token=hunter2secret")

			return nil
		},
		"address with a line break in its password": func(project *gittest.Repo, address string) []string {
			set(project, "remote.origin.url", strings.Replace(address, "http://", "http://me:hunter2secret\nsecret-part@", 1))

			return nil
		},
		"address with a line break after an @ in its password": func(project *gittest.Repo, address string) []string {
			set(project, "remote.origin.url", strings.Replace(address, "http://", "http://me:a@hunter2secret\nsecret-part@", 1))

			return nil
		},
		"address with a slash in its password": func(project *gittest.Repo, address string) []string {
			set(project, "remote.origin.url", strings.Replace(address, "http://", "http://me:a@hunter2secret/secret-part@", 1))

			return nil
		},
		"address that another stands for, with a slash in its password": func(project *gittest.Repo, address string) []string {
			set(project, "url."+strings.Replace(address, "http://", "http://me:hunter2secret/secret-part@", 1)+".insteadOf", "test:project")
			set(project, "remote.origin.url", "test:project")

			return nil
		},
		"address with a question mark in its password": func(project *gittest.Repo, address string) []string {
			set(project, "remote.origin.url", strings.Replace(address, "http://", "http://me:bad/hunter2secret?secret-part#x@", 1))

			return nil
		},
		"address that git decodes for ssh": func(project *gittest.Repo, _ string) []string {
			set(project, "remote.origin.url", "ssh://me:hunter2secret%2fsecret-part@host.invalid/project")

			return []string{"GIT_SSH_VARIANT=simple", "GIT_SSH=" + refusing}
		},
		"address with a semicolon after a # in its password": func(project *gittest.Repo, address string) []string {
			set(project, "remote.origin.url", strings.Replace(address, "http://", "http://me:aaaabbbbccccdddd#hunter2secret;secret-part://x@", 1))

			return nil
		},
		"address with an equals sign and a slash in its password": func(project *gittest.Repo, _ string) []string {
			set(project, "remote.origin.url", "ssh://octocat-work:hunter2secret=secret-part/x@host.invalid/project")

			return []string{"GIT_SSH_VARIANT=simple", "GIT_SSH=" + refusing}
		},
		"address with an ampersand after a # in its password": func(project *gittest.Repo, _ string) []string {
			set(project, "remote.origin.url", "ssh://me:aaaabbbb#ccccccccccccccccc:dddddddd&secret-part/x@host.invalid/project")

			return []string{"GIT_SSH_VARIANT=simple", "GIT_SSH=" + refusing}
		},
		"address that still has a percent sign when git has decoded it": func(project *gittest.Repo, _ string) []string {
			set(project, "remote.origin.url", "ssh://me:hunter2secret%25absecret-part@host.invalid/project")

			return []string{"GIT_SSH_VARIANT=simple", "GIT_SSH=" + refusing}
		},
		"address that is not valid UTF-8 when git has decoded it": func(project *gittest.Repo, _ string) []string {
			set(project, "remote.origin.url", "ssh://me:hunter2secret%E9secret-part@host.invalid/project")

			return []string{"GIT_SSH_VARIANT=simple", "GIT_SSH=" + refusing}
		},
		"address with a user name alone that git decodes": func(project *gittest.Repo, _ string) []string {
			set(project, "remote.origin.url", "ssh://hunter2secret%25ab%E9secret-part@host.invalid/project")

			return []string{"GIT_SSH_VARIANT=simple", "GIT_SSH=" + refusing}
		},
		"address with percent signs, which git reads and writes again": func(project *gittest.Repo, address string) []string {
			set(project, "credential.useHttpPath", "true")
			set(project, "remote.origin.url", address+"?token=a%2fsecret%2Bb&key=c;secret")

			return nil
		},
		"address that another stands for": func(project *gittest.Repo, address string) []string {
			set(project, "url."+address+"?token=hunter2secret&project=.insteadOf", "test:")
			set(project, "remote.origin.url", "test:project")

			return nil
		},
		"answer of the server": func(project *gittest.Repo, _ string) []string {
			set(project, "http.extraHeader", "X-Test: Token hunter2secret")

			return nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			origin, project := cloned(t)
			last := tip(origin, "HEAD")
			address := serveIf(t, origin, func(writer http.ResponseWriter, request *http.Request) bool {
				writer.Header().Set("Content-Type", "text/plain")

				header := request.Header.Get("X-Test")
				if header == "" {
					writer.Header().Set("WWW-Authenticate", `Basic realm="test"`)
					writer.WriteHeader(http.StatusUnauthorized)

					return false
				}

				writer.WriteHeader(http.StatusForbidden)
				_, _ = fmt.Fprintf(writer, "\x1b[2Jrefused \x1b]0;title\x07%s\a\n%s\n", header, strings.TrimPrefix(header, "Token ")) //nolint:gosec // This plays a server that repeats what it is sent.

				return false
			})

			set(project, "remote.origin.url", address)
			environ := append(configure(project, address), noProxy)

			reason := assertStale(t, prepared(t, project, t.TempDir(), environ...).ready(t), last).Stale.Error()
			t.Log(reason)

			if strings.Contains(reason, "secret") || strings.ContainsFunc(reason, func(char rune) bool { return char != '\n' && unicode.IsControl(char) }) {
				t.Errorf("the reason is %q", reason)
			}

			if !strings.HasPrefix(reason, "git printed: ") {
				t.Errorf("the reason %q does not come from git, so this test proves nothing", reason)
			}
		})
	}
}

func TestExplain(t *testing.T) {
	t.Parallel()

	settings := []setting{
		{name: "core.sshcommand", value: "SSHPASS=hunter2\tssh -p swordfish"},
		{name: "credential.https://a:b@host/.helper", value: "!f() {\necho one two\n}; f"}, //nolint:gosec // Not real.
		{name: "http.https://host/.extraheader", value: "Authorization: Basic c2VjcmV0"},
		{name: "http.https://other/.extraheader", value: "X-Token: Key abcde"},
		{name: "credential.helper", value: "!pw x y z"},
		{name: "url.https://host/?key=zebra.insteadof", value: "x:"},
		{name: "remote.origin.uploadpack", value: "KEY=one pack"},
		{name: "remote.origin.serveroption", value: "key=two"},
		{name: "credential.helper", value: "osxkeychain"},
		{name: "credential.helper", value: "/opt/tools/helper"},
		{name: "core.gitproxy", value: "gateway"},
		{name: "GIT_SSH_COMMAND", value: "SSHPASS=pass ssh -p tünnel99"},
		{name: "HTTPS_PROXY", value: "you:word@proxy"},
		{name: "GIT_SSH", value: ""},
		{name: "core.sshcommand", value: "KEY=abcd;prog"},
		{name: "credential.helper", value: "/run/me:token/helper"},
		{name: "core.gitproxy", value: "x9y8z7;prog"},
		{name: "remote.origin.uploadpack", value: "/opt/tools-2/a_b~c.d+e/pack"},
		{name: "http.proxy", value: "me:password@proxy"},
		{name: "credential.helper", value: "KEY=lion"},
		{name: "remote.origin.url", value: "https://host/project#key=tiger"},
		{name: "remote.origin.url", value: "https://host/a?lynx=otter&k=o+t/r#x?badger"},
		{name: "credential.usehttppath", value: "true"},
		{name: "remote.origin.url", value: "https://host/b?w%2folf%2Bcub;leopard,p%41&%41%42=100%25"},
		{name: "protocol.version", value: "2"},
		{name: "remote.origin.url", value: "https://u:heron\nstork@crane@host/project"},
		{name: "remote.origin.url", value: "https://git@host/project"},
		{name: "remote.origin.url", value: "https://u:a@goose@heath\nplover@host/project"},
		{name: "url.https://u:finch\nrobin@host/.insteadof", value: "https://u:raven\negret@host/"},
		{name: "url.https://u:quail\npipit@host/.pushinsteadof", value: "https://u:snipe\nlinnet@host/"},
	}

	for printed, want := range map[string]string{ //nolint:gosec // Not real.
		"cannot run SSHPASS=hunter2\tssh -p swordfish: no": "git printed: cannot run [core.sshcommand]: no",
		"bad port swordfish":                                       "git printed: bad port [core.sshcommand]",
		"line 2: echo one two":                                     "git printed: line 2: [credential.helper]",
		"got Authorization: Basic c2VjcmV0":                        "git printed: got [http.extraheader]",
		"got Basic c2VjcmV0":                                       "git printed: got [http.extraheader]",
		"got c2VjcmV0":                                             "git printed: got [http.extraheader]",
		"got abcde":                                                "git printed: got [http.extraheader]",
		"line 1: pw x y z":                                         "git printed: line 1: [credential.helper]",
		"proxy me:password@proxy":                                  "git printed: proxy [http.proxy]",
		"...rdfish: not found":                                     "git printed: ...[core.sshcommand]: not found",
		"https://host/?key=zebra/info":                             "git printed: https://host/?[url.insteadof]/info",
		"KEY=one pack: key=two":                                    "git printed: [remote.origin.uploadpack]: [remote.origin.serveroption]",
		"/opt/tools/helper, osxkeychain, gateway: not found":       "git printed: /opt/tools/helper, osxkeychain, gateway: not found",
		"SSHPASS=pass ssh -p tünnel99: 1":                          "git printed: [GIT_SSH_COMMAND]: 1",
		"proxy you:word@proxy":                                     "git printed: proxy [HTTPS_PROXY]",
		"...\ufffdnnel99: 1":                                       "git printed: ...[GIT_SSH_COMMAND]: 1",
		"KEY=abcd;prog: not found":                                 "git printed: [core.sshcommand]: not found",
		"no /run/me:token/helper":                                  "git printed: no [credential.helper]",
		"no x9y8z7;prog":                                           "git printed: no [core.gitproxy]",
		"no /opt/tools-2/a_b~c.d+e/pack":                           "git printed: no /opt/tools-2/a_b~c.d+e/pack",
		"no KEY=lion":                                              "git printed: no [credential.helper]",
		"https://host/project#key=tiger/info":                      "git printed: https://host/project#[remote.origin.url]/info",
		"https://host/a?lynx=otter&k=o+t/r#x?badger/info":          "git printed: https://host/a?[remote.origin.url]/info",
		"https://host/a%3Flynx%3Dotter%26k%3Do%2Bt/r%23":           "git printed: https://host/a%3F[remote.origin.url]%3D[remote.origin.url]%26k%3D[remote.origin.url]%23",
		"for w/olf+cub, w/olf%2Bcub, w%2Folf%2bcub, w%2folf%2Bcub": "git printed: for [remote.origin.url], [remote.origin.url], [remote.origin.url], [remote.origin.url]",
		"for w/olf%2Bcub%3Bleopard,pA%26AB=100%25/info":            "git printed: for [remote.origin.url]/info",
		"for leopard, pA, AB, 5%, %zz, 100%25%":                    "git printed: for [remote.origin.url], pA, AB, 5%, %zz, [remote.origin.url]%",
		"for p%41, %41%42":                                         "git printed: for [remote.origin.url], [remote.origin.url]",
		"...olf%2Bcub: no":                                         "git printed: ...[remote.origin.url]: no",
		"...Folf%2Bcub: no":                                        "git printed: ...[remote.origin.url]: no",
		"...2Folf%2Bcub: no":                                       "git printed: ...[remote.origin.url]: no",
		"for x%3Fbadger":                                           "git printed: for x%3F[remote.origin.url]",
		"one\ttwo\rthree":                                          "git printed: one two three",
		"at https://u:heron\nstork@crane@host/project/":            "git printed: at https://[remote.origin.url]@host/project/",
		"at https://u:heron%0Astork%40crane@host/project/":         "git printed: at https://[remote.origin.url]@host/project/",
		"at https://u:heron":                                       "git printed: at https://[remote.origin.url]",
		"stork@crane@host/project/":                                "git printed: [remote.origin.url]@host/project/",
		"at https://heath\nplover@host/project/":                   "git printed: at https://[remote.origin.url]@host/project/",
		"at https://git@host/project/":                             "git printed: at https://git@host/project/",
		"for heron, stork, crane, https://u:heron/stork":           "git printed: for [remote.origin.url], [remote.origin.url], [remote.origin.url], https://[remote.origin.url]/[remote.origin.url]",
		"for u:finch, robin, u:raven, egret":                       "git printed: for [url.insteadof], [url.insteadof], [url.insteadof], [url.insteadof]",
		"for u:quail, pipit, u:snipe, linnet":                      "git printed: for [url.pushinsteadof], [url.pushinsteadof], [url.pushinsteadof], [url.pushinsteadof]",
		"true version 2":                                           "git printed: true version 2",
		"\x1b[31mred\x1b[0m\a\u009b":                               "git printed: red",
		"":                                                         "git stopped without saying why",
	} {
		if got := explain(&git.CommandError{Args: []string{"fetch"}, Stderr: printed}, secretsIn(settings)).Error(); got != want {
			t.Errorf("explain(%q) = %q, want %q", printed, got, want)
		}
	}

	// Git's words are in this one too, and it must still be found.
	got := explain(fmt.Errorf("git: %w\nbad port swordfish", git.ErrStillRunning), secretsIn(settings))
	if !errors.Is(got, git.ErrStillRunning) || !strings.HasSuffix(got.Error(), "bad port [core.sshcommand]") {
		t.Errorf("explain = %v, want git.ErrStillRunning and no secret", got)
	}
}

// An address can hold anything before its last @, and git and its programs name each
// piece of it in their own way.
func TestExplainHidesUser(t *testing.T) {
	t.Parallel()

	const shown = "[remote.origin.url]"

	for _, test := range []struct{ user, printed, want string }{
		{"heron?x", "host: heron", "host: " + shown},
		{"u:abcd@heron#x", "host: heron", "host: " + shown},
		{"u:abcd/heron?stork#x", "at u:abcd/heron?stork", "at u:" + shown + "/" + shown + "?" + shown},
		{"heron[stork]crane", "heron, stork, crane", shown + ", " + shown + ", " + shown},
		{`heron\stork`, "heron, stork", shown + ", " + shown},
		{"u:heron%2fstork", "u:heron: refused, stork", "u:" + shown + ": refused, " + shown},
		{"u:heron%0astork", "u:heron, stork", shown + ", " + shown},
		{"u:heron\x01stork", "u:heron?stork", "u:" + shown + "?" + shown},
		{"u:x\x1bheron", "heron, u:x\x1bheron", shown + ", " + shown},
		{"u:x/\x1bheron", "host: \x1bheron", "host: " + shown},
		{"u:x/%1bheron", "host: \x1bheron", "host: " + shown},
		{"u:x/%1bheron", "host: ?heron", "host: ?" + shown},
		{"u:x/heron%252fstork", "host: heron%252fstork", "host: " + shown},
		{"x:a/1@cow@ox", "for cow@ox", "for " + shown},
		{"u:aaaa%3aheron=stork%2fx", "host: u:aaaa:heron=stork", "host: u:" + shown + ":" + shown},
		{"u:aaaa#cranecrane:heron&stork/x", "host: u:aaaa#cranecrane:heron&stork", "host: u:" + shown + "#" + shown + "&" + shown},
		{"u:aaaa#cranecrane%3aheron&stork%2fx", "host: u:aaaa#cranecrane:heron&stork", "host: u:" + shown + "#" + shown + "&" + shown},
		{"u:ab%3acd/x", "host: ab%3acd", "host: " + shown},
		{"u:crane;heronstork/x", "host: heronstork", "host: " + shown},
		{"octocat@x:heron", "heron, octocat", shown + ", " + shown},

		{"octocat", "octocat/project, octocat@host: refused", "octocat/project, " + shown + "@host: refused"},
		{"me%40example.com", "me@example.com@host: refused, me@example.com", shown + "@host: refused, me@example.com"},
		{"octocat:heron", "octocat/heron, octocat:heron@host: refused", "octocat/" + shown + ", " + shown + "@host: refused"},
		{"octocat:heron%25abstork", "octocat:heron%25abstork@host, heron%25abstork", shown + "@host, " + shown},
		{"octocat:heron%25abstork", "octocat:heron%abstork@host, heron%abstork", shown + "@host, " + shown},
		{"octocat:heron:stork@crane", "heron, stork, crane", shown + ", " + shown + ", " + shown},
		{"octocat:", "octocat: refused", "octocat: refused"},
		{"git", "git@host: refused", "git@host: refused"},
		{"git:heron", "git@host: heron", "git@host: " + shown},
	} {
		hidden := secretsIn([]setting{{name: "remote.origin.url", value: "https://" + test.user + "@host/project"}})
		if got := explain(&git.CommandError{Stderr: test.printed}, hidden).Error(); got != "git printed: "+test.want {
			t.Errorf("%q: explain(%q) = %q, want %q", test.user, test.printed, got, test.want)
		}
	}
}

// With an ordinary user name in the address, git's messages stay whole.
func TestExplainKeepsOrdinaryWords(t *testing.T) {
	t.Parallel()

	for _, address := range []string{
		"https://octocat@github.com/octocat/project", "https://user:madeup-pass@github.com/octo/project",
		"https://token:madeup-pass@github.com/octo/project", "https://host@github.com/octo/project",
	} {
		hidden := secretsIn([]setting{{name: "remote.origin.url", value: address}})

		for _, printed := range []string{
			"fatal: repository 'https://github.com/octocat/project/' not found",
			"remote: Permission to octocat/project.git denied to octocat.",
			"remote: Invalid username or password.",
			"remote: The token has expired. Create a new personal access token.",
			"fatal: unable to access 'https://github.com/octocat/project/': Could not resolve host: github.com",
			"Host key verification failed.\nfatal: Could not read from remote repository.",
		} {
			if got := explain(&git.CommandError{Stderr: printed}, hidden).Error(); got != "git printed: "+printed {
				t.Errorf("%s: explain(%q) = %q", address, printed, got)
			}
		}
	}
}

func TestFetchBaseReadsNoOtherConfiguration(t *testing.T) {
	t.Parallel()

	origin, project := cloned(t)
	system := filepath.Join(t.TempDir(), "system")
	write(t, system, "[http]\n\textraHeader = \"Authorization: "+wantedHeader+"\"\n")

	record := filepath.Join(t.TempDir(), "record")
	program := script(t, "git", "PATH='"+os.Getenv("PATH")+"'\nexport PATH\n"+
		"case \"$*\" in *' fetch '*|*' ls-remote '*) env | grep '^GIT_CONFIG_[GSN]' >>'"+record+"';; esac\nexec git \"$@\"\n")

	store := prepared(t, project, t.TempDir(), noProxy, "PATH="+filepath.Dir(program), "GIT_CONFIG_SYSTEM="+system, "GIT_CONFIG_NOSYSTEM=0").ready(t)

	set(project, "remote.origin.url", serve(t, origin))
	assertFresh(t, store, "main", addFile(origin, "next"))

	if _, err := store.FetchBase(t.Context(), "missing"); !errors.Is(err, ErrNoSuchBranch) {
		t.Errorf("error = %v, want ErrNoSuchBranch", err)
	}

	recorded, err := os.ReadFile(record) //nolint:gosec // The test chose this path.
	if err != nil {
		t.Fatal(err)
	}

	for _, want := range []string{"GIT_CONFIG_GLOBAL=/dev/null\n", "GIT_CONFIG_SYSTEM=/dev/null\n", "GIT_CONFIG_NOSYSTEM=1\n"} {
		if got := strings.Count(string(recorded), want); got != 3 {
			t.Errorf("%d of 3 commands had %q", got, want)
		}
	}
}
