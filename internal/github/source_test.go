package github

import (
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"maps"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// use is a name or a text in the source of this package, and the function that it stands
// in, or the kind of the declaration outside of one.
type use struct {
	what, where string
}

// allowed holds every use of what can post to GitHub or name a state. Section 9 of the
// plan allows one place in the code that can produce a success status, which is Pass.
var allowed = []use{
	// The state that womm posts. The status that it reads may have any.
	{"StateSuccess", "const"},
	{"StateSuccess", "Client.status"},
	{"StateSuccess", "Client.Pass"},
	{"StateFailure", "const"},
	{"StateFailure", "Client.status"},
	{"StateFailure", "Client.Fail"},
	{"StatePending", "const"},
	{"StatePending", "Client.status"},
	{"StateError", "const"},
	{"StateError", "Client.status"},
	{"text success", "const"},
	{"text pending", "const"},
	{"text state", "type"},
	{"text state", "Client.PullRequests"},
	{"text state", "Client.postStatus"},
	{"postStatus", "Client.postStatus"},
	{"postStatus", "Client.Pass"},
	{"postStatus", "Client.Fail"},
	// A token is for a request, and for noticing it in an answer.
	{"Reveal", "Token.Reveal"},
	{"Reveal", "Client.try"},
	{"Reveal", "Client.refusal"},

	// Nothing else here may ask for a tick, because other packages could call it.
	{"Pass", "Client.Pass"},

	// Who writes to GitHub, one line for each. A new one must not send a state.
	{"write", "type"},
	{"write", "Client.write"},
	{"write", "Client.postStatus"},
	{"MethodPost", "Client.postStatus"},
	{"write", "Client.createComment"},
	// Nothing else here may ask for a comment, for the same reason as with Pass.
	{"Comment", "Client.Comment"},
	{"comment", "Client.Comment"},
	{"comment", "Client.comment"},
	// It takes a look for success, which must stay impossible for a status.
	{"errFound", "var"},
	{"errFound", "Client.createComment"},
	{"MethodPost", "Client.createComment"},
	{"write", "Client.updateComment"},
	{"MethodPatch", "Client.updateComment"},

	// The one way to GitHub.
	{"try", "Client.try"},
	{"try", "Client.getPage"},
	{"try", "Client.write"},
	{"http.NewRequestWithContext", "Client.try"},
	{"http.Client", "type"},
	{"http.Client", "NewClient"},
	{"http.Transport", "NewClient"},
	{"net.OpError", "unreachable"},
	{"net.OpError", "neverConnected"},
	{"tls.CertificateVerificationError", "unreachable"},
	{"Do", "Client.try"},
	// These two are of a sync.Once.
	{"Do", "Client.ownAccount"},
	{"Do", "Login.Token"},
}

// callers holds every use of the names Pass and Reveal outside of this package, of Comment
// but for the setting of that name, of Post in internal/marking and where that is imported,
// and there of post, which takes a made-up run too, and of the steps of its Comment.
var callers = map[use]int{
	{"Post", "internal/marking: Post"}:         1,
	{"Post", "internal/cli: marker.post"}:      1,
	{"Pass", "internal/marking: type"}:         1,
	{"Pass", "internal/marking: posting.post"}: 1,
	{"post", "internal/marking: Post"}:         1,
	{"post", "internal/marking: posting.post"}: 1,
	// Its own name, and the call of the one above.
	{"post", "internal/marking: post"}: 2,

	{"Comment", "internal/marking: Comment"}:         1,
	{"Comment", "internal/marking: type"}:            1,
	{"Comment", "internal/marking: commenting.each"}: 1,

	{"Comment", "internal/cli: marker.comment"}: 1,
	// It is for what takes the token out of a text.
	{"Reveal", "internal/cli: marker.prepare"}: 1,

	{"wait", "internal/marking: Comment"}:            1,
	{"wait", "internal/marking: commenting.wait"}:    1,
	{"comment", "internal/marking: commenting.wait"}: 1,
	// Its own name, and below the package with the text that one is missing.
	{"comment", "internal/marking: commenting.comment"}: 1,
	{"comment", "internal/marking: commenting.text"}:    1,
	{"each", "internal/marking: commenting.comment"}:    1,
	{"each", "internal/marking: commenting.each"}:       1,
}

var (
	watched = []string{
		"StateSuccess", "StateFailure", "StatePending", "StateError", "postStatus", "write", "try", "errFound",
		"MethodPost", "MethodPut", "MethodPatch", "MethodDelete",
		"Do", "RoundTrip", "Post", "PostForm", "Pass", "Reveal", "Comment", "comment",
	}

	// harmless is what the package uses of net/http that sends nothing.
	harmless = regexp.MustCompile(`^http\.(Status\w+|MethodGet|Header|Request|Response|Protocols|ProxyFromEnvironment|ErrUseLastResponse)$`)

	writingMethod = regexp.MustCompile(`(?i:^(POST|PUT|PATCH|DELETE)$)|\b(POST|PUT|PATCH|DELETE)\b`)
	keyState      = regexp.MustCompile(`(?i)^state$|"state"`)
)

// It cannot notice a program that sends something, such as gh, or a text that was put
// together on purpose. See docs/decisions/2026-12-31-posting-a-status.md.
func TestOnlyPassPostsSuccess(t *testing.T) {
	t.Parallel()

	root := filepath.Join("..", "..")
	found, outside := map[use]int{}, map[use]int{}

	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir() && path != root && strings.HasPrefix(entry.Name(), "."):
			return filepath.SkipDir
		case entry.IsDir() || !strings.HasSuffix(path, ".go") || strings.HasSuffix(path, "_test.go"):
			return nil
		}

		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}

		folder, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil || filepath.ToSlash(folder) == "internal/githubtest" {
			return err
		}

		ours := filepath.ToSlash(folder) == "internal/github"

		for _, one := range file.Imports {
			if problem := canSend(one, ours); problem != "" {
				t.Errorf("%s imports %s%s", path, one.Path.Value, problem)
			}
		}

		for _, declaration := range file.Decls {
			if ours {
				noteUses(declaration, found)
			} else {
				notePass(file, declaration, filepath.ToSlash(folder), outside)
			}
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	// What is left of the setting called Comment.
	maps.DeleteFunc(outside, func(_ use, times int) bool { return times == 0 })

	if !maps.Equal(outside, callers) {
		t.Errorf("the names of callers are used in %v, want %v", outside, callers)
	}

	for one := range found {
		if !slices.Contains(allowed, one) {
			t.Errorf("%s is used in %s, which is not allowed", one.what, one.where)
		}
	}

	for _, one := range allowed {
		switch times := found[one]; {
		case times == 0:
			t.Errorf("%s is not used in %s any more", one.what, one.where)
		case times > 1 && (one.where == "const" || one.where == "var"):
			t.Errorf("%s is used in %d declarations, so it can have a second name", one.what, times)
		}
	}
}

// libraries are the packages from outside that womm may import. None of them sends
// anything.
var libraries = []string{"go.yaml.in/yaml/v4"}

// canSend returns what is wrong if a file imports a package that can make a connection.
func canSend(one *ast.ImportSpec, ours bool) string {
	path, _ := strconv.Unquote(one.Path.Value)

	first, _, _ := strings.Cut(path, "/")

	switch {
	// Only a package from outside of the standard library has a dot there.
	case strings.Contains(first, ".") && !strings.HasPrefix(path, "github.com/AdamAkhlaq/womm/") && !slices.Contains(libraries, path):
		return ", and nobody has looked whether that can make a connection"
	case path == "log/syslog":
		return ", which can make a connection"
	case path != "net" && path != "crypto/tls" && !strings.HasPrefix(path, "net/"), path == "net/url", path == "net/netip":
		return ""
	case !ours:
		return ", and only internal/github may talk to GitHub"
	case one.Name != nil || !slices.Contains([]string{"net", "net/http", "crypto/tls"}, path):
		return ", which this test does not watch"
	default:
		return ""
	}
}

// noteNames notes each watched constant or variable that is set to anything but a text or
// a new error with one, because what it is set to is a second name for it.
func noteNames(values *ast.ValueSpec, where string, found map[use]int) {
	for i, name := range values.Names {
		if slices.Contains(watched, name.Name) && (i >= len(values.Values) || !isNew(values.Values[i])) {
			found[use{"a second name for " + name.Name, where}]++
		}
	}
}

func isNew(value ast.Expr) bool {
	if call, ok := value.(*ast.CallExpr); ok && len(call.Args) == 1 {
		function, _ := call.Fun.(*ast.SelectorExpr)
		if function == nil || function.Sel.Name != "New" {
			return false
		}

		from, _ := function.X.(*ast.Ident)
		if from == nil || from.Name != "errors" {
			return false
		}

		value = call.Args[0]
	}

	_, ok := value.(*ast.BasicLit)

	return ok
}

// notePass notes every use of the name, also in an interface or as a value, because any
// other package could be handed a client in that way. It does the same for the other names of
// callers.
func notePass(file *ast.File, declaration ast.Decl, folder string, found map[use]int) {
	noteName("Pass", declaration, folder, found)
	noteName("Reveal", declaration, folder, found)

	// That package has the setting, and a name for it.
	if folder != "internal/config" {
		noteName("Comment", declaration, folder, found)
	}

	if folder == "internal/marking" {
		for _, name := range []string{"post", "wait", "comment", "each"} {
			noteName(name, declaration, folder, found)
		}
	}

	if folder == "internal/marking" || slices.ContainsFunc(file.Imports, func(one *ast.ImportSpec) bool {
		return one.Path.Value == `"github.com/AdamAkhlaq/womm/internal/marking"`
	}) {
		noteName("Post", declaration, folder, found)
	}
}

func noteName(wanted string, declaration ast.Decl, folder string, found map[use]int) {
	where := folder + ": " + place(declaration)

	ast.Inspect(declaration, func(node ast.Node) bool {
		if name, ok := node.(*ast.Ident); ok && name.Name == wanted {
			found[use{wanted, where}]++
		}

		// Only a value with fields has another name after it, as the setting has.
		if of, ok := node.(*ast.SelectorExpr); ok {
			if inner, ok := of.X.(*ast.SelectorExpr); ok && inner.Sel.Name == "Comment" && wanted == "Comment" {
				found[use{wanted, where}]--
			}
		}

		return true
	})
}

// Only a client can reach GitHub. In the tests of other packages one function makes it, with
// a made-up token and the address of a stand-in. A womm that a test starts has both from
// gittest.Environ, unless the test gives it others. So every package with tests that can have
// a client or a womm also calls githubtest.LeadNowhere.
func TestWhoMakesAClient(t *testing.T) {
	t.Parallel()

	root := filepath.Join("..", "..")
	found := map[use]int{}
	// tested, able and kept hold folders.
	tested, able, kept := map[string]bool{}, map[string]bool{}, map[string]bool{}

	err := filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		switch {
		case err != nil:
			return err
		case entry.IsDir() && path != root && strings.HasPrefix(entry.Name(), "."):
			return filepath.SkipDir
		case entry.IsDir() || !strings.HasSuffix(path, ".go"):
			return nil
		}

		folder, err := filepath.Rel(root, filepath.Dir(path))
		if err != nil {
			return err
		}

		folder = filepath.ToSlash(folder)

		file, err := parser.ParseFile(token.NewFileSet(), path, nil, 0)
		if err != nil {
			return err
		}

		here := map[use]int{}
		for _, declaration := range file.Decls {
			noteName("NewClient", declaration, folder, here)
		}

		able[folder] = able[folder] || len(here) > 0 || canStart(file)

		if folder != "internal/github" {
			for one, times := range here {
				found[one] += times
			}
		}

		if strings.HasSuffix(path, "_test.go") {
			tested[folder] = true
			kept[folder] = kept[folder] || leadsNowhere(file)
		}

		return nil
	})
	if err != nil {
		t.Fatal(err)
	}

	want := map[use]int{
		{"NewClient", "internal/cli: newMarker"}:                  1,
		{"NewClient", "internal/doctor: examination.findAccount"}: 1,
		{"NewClient", "internal/marking: standIn"}:                1,
	}
	if !maps.Equal(found, want) {
		t.Errorf("NewClient is used in %v, want %v", found, want)
	}

	// These two start no womm. The first is the stand-in, and the second only asks go what
	// womm is made of.
	delete(able, "internal/githubtest")
	delete(able, "internal/terminaltest")

	for folder := range tested {
		if able[folder] && !kept[folder] {
			t.Errorf("the tests of %s could reach the real GitHub. Call githubtest.LeadNowhere in their TestMain, and githubtest.AssertNowhere in a test", folder)
		}
	}
}

// canStart reports whether a file can start a womm, or use a part of it that makes a client.
func canStart(file *ast.File) bool {
	const ours = "github.com/AdamAkhlaq/womm/"

	can := slices.ContainsFunc(file.Imports, func(one *ast.ImportSpec) bool {
		path, _ := strconv.Unquote(one.Path.Value)

		return path == ours+"internal/cli" || path == ours+"internal/doctor" || path == ours+"internal/githubtest"
	})

	ast.Inspect(file, func(node ast.Node) bool {
		if text, ok := node.(*ast.BasicLit); ok && strings.Contains(text.Value, "cmd/womm") {
			can = true
		}

		return true
	})

	return can
}

// leadsNowhere reports whether a file both calls LeadNowhere and has TestMain.
func leadsNowhere(file *ast.File) bool {
	main, calls := false, false

	ast.Inspect(file, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.FuncDecl:
			main = main || node.Recv == nil && node.Name.Name == "TestMain"
		case *ast.CallExpr:
			name, ok := node.Fun.(*ast.SelectorExpr)
			calls = calls || ok && name.Sel.Name == "LeadNowhere"
		}

		return true
	})

	return main && calls
}

// place returns the function that a declaration is, or its kind.
func place(declaration ast.Decl) string {
	where := ""

	switch declaration := declaration.(type) {
	case *ast.GenDecl:
		where = declaration.Tok.String()
	case *ast.FuncDecl:
		where = declaration.Name.Name

		if declaration.Recv != nil {
			receiver := declaration.Recv.List[0].Type
			if pointer, ok := receiver.(*ast.StarExpr); ok {
				receiver = pointer.X
			}

			if name, ok := receiver.(*ast.Ident); ok {
				where = name.Name + "." + where
			}
		}
	}

	return where
}

func noteUses(declaration ast.Decl, found map[use]int) {
	where := place(declaration)

	ast.Inspect(declaration, func(node ast.Node) bool {
		switch node := node.(type) {
		case *ast.ValueSpec:
			noteNames(node, where, found)
		case *ast.Ident:
			if slices.Contains(watched, node.Name) {
				found[use{node.Name, where}]++
			}
		case *ast.SelectorExpr:
			from, _ := node.X.(*ast.Ident)
			if from == nil || !slices.Contains([]string{"http", "net", "tls"}, from.Name) {
				break
			}

			// The methods are watched by their names.
			if name := from.Name + "." + node.Sel.Name; !harmless.MatchString(name) && !strings.HasPrefix(name, "http.Method") {
				found[use{name, where}]++
			}
		case *ast.BasicLit:
			if node.Kind == token.STRING {
				noteText(node.Value, where, found)
			}
		}

		return true
	})
}

func noteText(quoted, where string, found map[use]int) {
	text, _ := strconv.Unquote(quoted)

	for _, state := range []string{"success", "pending"} {
		if strings.Contains(strings.ToLower(text), state) {
			found[use{"text " + state, where}]++
		}
	}

	if keyState.MatchString(text) {
		found[use{"text state", where}]++
	}

	if writingMethod.MatchString(text) {
		found[use{"text of a method that writes", where}]++
	}
}
