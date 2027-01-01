package fingerprint

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"math/rand/v2"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/config"
)

var (
	id1   = strings.Repeat("1a", 20)
	id2   = strings.Repeat("2b", 20)
	id3   = strings.Repeat("3c", 20)
	long1 = strings.Repeat("1a", 32)
	long2 = strings.Repeat("2b", 32)
	long3 = strings.Repeat("3c", 32)
)

// example has two of everything whose order may or may not count, and no list in
// the order in which it is hashed unless its order counts.
func example() *SetupInput {
	return &SetupInput{
		Definition: SetupDefinition{Run: "npm ci", Files: []string{"*.lock", "!old.lock"}, Cache: []string{"node_modules", "!node_modules/.cache"}},
		Files:      Files{{"yarn.lock", "100644", id1, "file", id1}, {"a.lock", "100755", id2, "executable", id3}},
		Versions:   Versions{{"node --version", long1}, {"npm --version", long2}},
		Machine:    Machine{OS: "linux", Arch: "amd64"},
		Environment: Environment{
			Set:       []Variable{{"NODE_ENV", SetTo("test")}, {"CI", SetTo("1")}},
			Inherited: []Variable{{"REGION", SetTo("eu")}, {"MIRROR", NotSet()}},
		},
		Copied: CopiedFiles{{".env", ContentOf([]byte("A=1")), false}, {".bin/tool", ContentOf([]byte("#!/bin/sh")), true}},
	}
}

func smallest() *SetupInput {
	return &SetupInput{Definition: SetupDefinition{Run: "make"}, Machine: Machine{OS: "darwin", Arch: "arm64"}}
}

func setupOf(t *testing.T, input *SetupInput) Setup {
	t.Helper()

	setup, err := OfSetup(input)
	if err != nil {
		t.Fatal(err)
	}

	return setup
}

// These values are those of formatVersion 3. If this test fails, the same input has
// other bytes than before, and passes and setup caches are found by fingerprint. So
// raise formatVersion together with these values, and never change them alone.
func TestGoldenValues(t *testing.T) {
	t.Parallel()

	long := example()
	long.Files = Files{{"yarn.lock", "120000", long1, "link", long3}, {"lib", "160000", long2, "", ""}}

	edges := example()
	edges.Definition.Run = manyBytes("x")
	edges.Environment.Set[0].Value = SetTo("")
	edges.Environment.Inherited[0].Value = SetTo("")
	edges.Copied[0].Content = ContentOf(nil)
	edges.Copied[1].Content = ContentOf([]byte(manyBytes("x")))

	for name, test := range map[string]struct {
		input *SetupInput
		want  string
	}{
		"smallest":       {smallest(), "7ed83db7770f5f1f3710b85c94d1c5c4c8e1bf2b580722eef4afdbc50e45a892"},
		"example":        {example(), "901d3a06fadcde1f4034004d0e50f5ad3c0e1fdd89966e60476b02d0a0848452"},
		"SHA-256 object": {long, "8eada3d1c9b7e98afa83e563980b4ac58c1f5f6aec8c68567a08a50b20ea2d8e"},
		"long and empty": {edges, "ba6aa01049bfc313299a97d815c7310fe9ce8536691eef22405d043cdeaaf845"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := setupOf(t, test.input).Fingerprint.String(); got != test.want {
				t.Errorf("got %s, want %s", got, test.want)
			}
		})
	}
}

// change is one difference from the example. It belongs to a field of SetupInput and
// shows in one part of Setup.
type change struct {
	name, field, part string
	make              func(*SetupInput)
}

func changes() []change {
	return []change{
		{"command", "Definition.Run", "Definition", func(i *SetupInput) { i.Definition.Run = "npm ci " }},
		{"pattern", "Definition.Files", "Definition", func(i *SetupInput) { i.Definition.Files[0] = "**/*.lock" }},
		{"one pattern less", "Definition.Files", "Definition", func(i *SetupInput) { i.Definition.Files = i.Definition.Files[:1] }},
		{"order of patterns", "Definition.Files", "Definition", func(i *SetupInput) { slices.Reverse(i.Definition.Files) }},
		{"cache entry", "Definition.Cache", "Definition", func(i *SetupInput) { i.Definition.Cache[0] = "node_modules/" }},
		{"no cache entries", "Definition.Cache", "Definition", func(i *SetupInput) { i.Definition.Cache = nil }},
		{"order of cache entries", "Definition.Cache", "Definition", func(i *SetupInput) { slices.Reverse(i.Definition.Cache) }},

		{"file renamed", "Files.Path", "Files", func(i *SetupInput) { i.Files[0].Path = "Yarn.lock" }},
		{"file executable", "Files.Mode", "Files", func(i *SetupInput) { i.Files[0].Mode = "100755" }},
		{"file now a link", "Files.Mode", "Files", func(i *SetupInput) { i.Files[0].Mode, i.Files[0].Kind = "120000", "link" }},
		{"link written as a file", "Files.Kind", "Files", func(i *SetupInput) { i.Files[0].Mode = "120000" }},
		{"file that looks like a program", "Files.Kind", "Files", func(i *SetupInput) { i.Files[0].Kind = "executable" }},
		{"program that looks like a file", "Files.Kind", "Files", func(i *SetupInput) { i.Files[1].Kind = "file" }},
		{"file now a submodule", "Files.Mode", "Files", func(i *SetupInput) { i.Files[0].Mode, i.Files[0].Kind, i.Files[0].Written = "160000", "", "" }},
		{"content of a file", "Files.Hash", "Files", func(i *SetupInput) { i.Files[0].Hash = id2 }},
		{"object format", "Files.Hash", "Files", func(i *SetupInput) {
			i.Files = Files{{"yarn.lock", "100644", long1, "file", long1}, {"a.lock", "100755", long2, "executable", long3}}
		}},
		{"two files swapped", "Files.Hash", "Files", func(i *SetupInput) { i.Files[0].Hash, i.Files[1].Hash = id2, id1 }},
		{"content in the clean copy", "Files.Written", "Files", func(i *SetupInput) { i.Files[0].Written = id2 }},
		{"two contents swapped", "Files.Written", "Files", func(i *SetupInput) { i.Files[0].Written, i.Files[1].Written = id3, id1 }},
		{"one file less", "Files.Path", "Files", func(i *SetupInput) { i.Files = i.Files[:1] }},

		{"versions command", "Versions.Command", "Versions", func(i *SetupInput) { i.Versions[0].Command = "node -v" }},
		{"version", "Versions.Output", "Versions", func(i *SetupInput) { i.Versions[0].Output = long2 }},
		{"order of versions", "Versions.Command", "Versions", func(i *SetupInput) { slices.Reverse(i.Versions) }},
		{"no versions", "Versions.Command", "Versions", func(i *SetupInput) { i.Versions = nil }},

		{"operating system", "Machine.OS", "Machine", func(i *SetupInput) { i.Machine.OS = "darwin" }},
		{"processor", "Machine.Arch", "Machine", func(i *SetupInput) { i.Machine.Arch = "arm64" }},

		{"set name", "Environment.Set.Name", "Environment", func(i *SetupInput) { i.Environment.Set[0].Name = "node_env" }},
		{"set value", "Environment.Set.Value", "Environment", func(i *SetupInput) { i.Environment.Set[0].Value = SetTo("production") }},
		{"one variable less", "Environment.Set.Name", "Environment", func(i *SetupInput) { i.Environment.Set = i.Environment.Set[:1] }},
		{"inherited name", "Environment.Inherited.Name", "Environment", func(i *SetupInput) { i.Environment.Inherited[0].Name = "ZONE" }},
		{"inherited value", "Environment.Inherited.Value", "Environment", func(i *SetupInput) { i.Environment.Inherited[0].Value = SetTo("us") }},
		{"inherited, now empty", "Environment.Inherited.Value", "Environment", func(i *SetupInput) { i.Environment.Inherited[0].Value = SetTo("") }},
		{"inherited, now not set", "Environment.Inherited.Value", "Environment", func(i *SetupInput) { i.Environment.Inherited[0].Value = NotSet() }},
		{"not set, now empty", "Environment.Inherited.Value", "Environment", func(i *SetupInput) { i.Environment.Inherited[1].Value = SetTo("") }},
		{"set, now inherited", "Environment.Inherited.Name", "Environment", func(i *SetupInput) {
			i.Environment.Inherited = append(i.Environment.Inherited, i.Environment.Set[0])
			i.Environment.Set = i.Environment.Set[1:]
		}},

		{"copied file renamed", "Copied.Path", "Copied", func(i *SetupInput) { i.Copied[0].Path = ".env.local" }},
		{"copied content", "Copied.Content", "Copied", func(i *SetupInput) { i.Copied[0].Content = ContentOf([]byte("A=2")) }},
		{"copied and empty", "Copied.Content", "Copied", func(i *SetupInput) { i.Copied[0].Content = ContentOf(nil) }},
		{"copied, now executable", "Copied.Executable", "Copied", func(i *SetupInput) { i.Copied[0].Executable = true }},
		{"nothing copied", "Copied.Path", "Copied", func(i *SetupInput) { i.Copied = nil }},
	}
}

func TestEachChangeShowsInItsPartOnly(t *testing.T) {
	t.Parallel()

	before := setupOf(t, example())
	seen := map[Fingerprint]string{before.Fingerprint: "no change"}

	for _, c := range changes() {
		input := example()
		c.make(input)

		after := setupOf(t, input)
		if other, found := seen[after.Fingerprint]; found {
			t.Errorf("%s: the fingerprint is the same as for %s", c.name, other)
		}

		seen[after.Fingerprint] = c.name

		for part := range reflect.TypeFor[Setup]().Fields() {
			was, is := reflect.ValueOf(before).FieldByIndex(part.Index), reflect.ValueOf(after).FieldByIndex(part.Index)
			if changed, want := !was.Equal(is), part.Name == c.part || part.Name == "Fingerprint"; changed != want {
				t.Errorf("%s: %s changed: %t, want %t", c.name, part.Name, changed, want)
			}
		}
	}
}

// A field that is added to the input and not to the hash fails here, unless its
// author writes a case for it, which then fails above.
func TestEachFieldHasAChange(t *testing.T) {
	t.Parallel()

	fields := leaves(reflect.TypeFor[SetupInput](), "")

	covered := map[string]bool{}
	for _, c := range changes() {
		covered[c.field] = true

		if !slices.Contains(fields, c.field) {
			t.Errorf("%s: there is no field %s", c.name, c.field)
		}
	}

	for _, field := range fields {
		if !covered[field] {
			t.Errorf("nothing changes the field %s", field)
		}
	}
}

func leaves(kind reflect.Type, path string) []string {
	if kind.Kind() == reflect.Slice {
		kind = kind.Elem()
	}

	whole := []reflect.Type{reflect.TypeFor[Value](), reflect.TypeFor[Content](), reflect.TypeFor[Fingerprint](), reflect.TypeFor[CheckSetup](), reflect.TypeFor[History]()}
	if kind.Kind() != reflect.Struct || slices.Contains(whole, kind) {
		return []string{path}
	}

	var found []string
	for field := range kind.Fields() {
		found = append(found, leaves(field.Type, strings.TrimPrefix(path+"."+field.Name, "."))...)
	}

	return found
}

// A setting that is added to womm.yml must be hashed or be left out on purpose.
func TestEachSettingIsDecided(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		settings  reflect.Type
		hashed    []string
		notHashed []string
	}{
		{reflect.TypeFor[config.Setup](), []string{"Run", "Files", "Cache"}, []string{"Timeout"}},
		{reflect.TypeFor[config.Env](), []string{"Set", "Inherit"}, []string{"InheritUntracked"}},
	} {
		for field := range test.settings.Fields() {
			if !slices.Contains(slices.Concat(test.hashed, test.notHashed), field.Name) {
				t.Errorf("%s.%s is new: decide whether the setup fingerprint covers it, and say so in the note", test.settings, field.Name)
			}
		}
	}
}

func TestOrderOfTheCallerDoesNotCount(t *testing.T) {
	t.Parallel()

	input := example()
	slices.Reverse(input.Files)
	slices.Reverse(input.Environment.Set)
	slices.Reverse(input.Environment.Inherited)
	slices.Reverse(input.Copied)

	if got, want := setupOf(t, input), setupOf(t, example()); got != want {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestInputIsNotChanged(t *testing.T) {
	t.Parallel()

	input := example()
	setupOf(t, input)

	if want := example(); !reflect.DeepEqual(input, want) {
		t.Errorf("got %v, want %v", input, want)
	}
}

func TestInputsThatLookAlike(t *testing.T) {
	t.Parallel()

	definition := func(run string, files, cache []string) encoding {
		return encoded(t, (&SetupDefinition{run, files, cache}).encode)
	}
	environment := func(set, inherited []Variable) encoding {
		return encoded(t, Environment{set, inherited}.encode)
	}
	a := []Variable{{"A", SetTo("")}}

	for name, pair := range map[string][2]encoding{
		"text moved between entries":    {definition("r", []string{"ab", "c"}, nil), definition("r", []string{"a", "bc"}, nil)},
		"one entry or two":              {definition("r", []string{"a", "b"}, nil), definition("r", []string{"ab"}, nil)},
		"no entry or an empty one":      {definition("r", nil, nil), definition("r", []string{""}, nil)},
		"entry moved between lists":     {definition("r", []string{"a", "b"}, nil), definition("r", []string{"a"}, []string{"b"})},
		"text moved to the command":     {definition("ra", []string{"b"}, nil), definition("r", []string{"ab"}, nil)},
		"variable not set or empty":     {environment(nil, a), environment(nil, []Variable{{"A", NotSet()}})},
		"variable set or inherited":     {environment(a, nil), environment(nil, a)},
		"text moved from name to value": {environment([]Variable{{"AB", SetTo("C")}}, nil), environment([]Variable{{"A", SetTo("BC")}}, nil)},
		"no files or no copied files":   {encoded(t, Files{}.encode), encoded(t, CopiedFiles{}.encode)},
		"no files or no versions":       {encoded(t, Files{}.encode), encoded(t, Versions{}.encode)},
		"capitals":                      {encoded(t, Files{{"A", "100644", id1, "file", id1}}.encode), encoded(t, Files{{"a", "100644", id1, "file", id1}}.encode)},
		"Unicode form":                  {encoded(t, Files{{"\u00e9", "100644", id1, "file", id1}}.encode), encoded(t, Files{{"e\u0301", "100644", id1, "file", id1}}.encode)},
		"link or a file with its text":  {encoded(t, Files{{"a", "120000", id1, "link", id1}}.encode), encoded(t, Files{{"a", "120000", id1, "file", id1}}.encode)},
		"content stored or written":     {encoded(t, Files{{"a", "100644", id1, "file", id2}}.encode), encoded(t, Files{{"a", "100644", id2, "file", id1}}.encode)},
		"bytes that are not UTF-8":      {encoded(t, Files{{"\xff", "100644", id1, "file", id1}}.encode), encoded(t, Files{{"\xfe", "100644", id1, "file", id1}}.encode)},
	} {
		if bytes.Equal(pair[0], pair[1]) {
			t.Errorf("%s: both give %q", name, pair[0])
		}
	}
}

// manyBytes is longer than 16 bits can count.
func manyBytes(end string) string { return strings.Repeat("a", 70_000) + end }

func TestAllOfALongTextCounts(t *testing.T) {
	t.Parallel()

	of := func(end string) map[string]encoding {
		return map[string]encoding{
			"command": encoded(t, (&SetupDefinition{Run: manyBytes(end)}).encode),
			"value":   encoded(t, Environment{Set: []Variable{{"A", SetTo(manyBytes(end))}}}.encode),
			"content": encoded(t, CopiedFiles{{"a", ContentOf([]byte(manyBytes(end))), false}}.encode),
		}
	}

	other := of("y")
	for name, e := range of("x") {
		if bytes.Equal(e, other[name]) {
			t.Errorf("the end of a long %s does not count", name)
		}
	}

	// No text can be long enough to show that no part of its length is lost.
	var e encoding

	e.count(math.MaxInt)

	if want := binary.BigEndian.AppendUint64(nil, math.MaxInt); !bytes.Equal(e, want) {
		t.Errorf("got %x, want %x", e, want)
	}
}

func TestCacheKey(t *testing.T) {
	t.Parallel()

	one, two := setupOf(t, example()), setupOf(t, smallest())
	keys := map[string]string{}

	for _, test := range []struct {
		setup Setup
		path  string
	}{
		{one, "/copies/a"}, {two, "/copies/a"}, {one, "/copies/b"}, {one, "/copies/a/copies/b"}, {one, "/copies"}, {one, "/"},
	} {
		key, err := test.setup.CacheKey(test.path)
		if err != nil {
			t.Fatal(err)
		}

		if _, err = Parse(key); err != nil {
			t.Errorf("%q is not a key: %v", key, err)
		}

		if other, found := keys[key]; found {
			t.Errorf("%s has the key of %s", test.path, other)
		}

		keys[key] = test.path
	}

	// It changes with formatVersion, as those of TestGoldenValues do.
	if got, _ := one.CacheKey("/copies/a"); got != "9fe7486b158759fc9768f1bc39f35fae06d1715078e75f677089f77fcba1c4b6" {
		t.Errorf("got %s", got)
	}
}

func TestCacheKeyRefuses(t *testing.T) {
	t.Parallel()

	good, forgotten := setupOf(t, example()), setupOf(t, example())
	forgotten.Fingerprint = Fingerprint{}

	for name, test := range map[string]struct {
		setup Setup
		path  string
		want  string
	}{
		"no setup":       {Setup{}, "/copies/a", "there is none"},
		"only parts":     {forgotten, "/copies/a", "there is none"},
		"no path":        {good, "", `clean copy, "", is not an absolute path`},
		"relative path":  {good, "copies/a", "is not an absolute path"},
		"needless slash": {good, "/copies/a/", "in its simplest form"},
	} {
		key, err := test.setup.CacheKey(test.path)
		if _, ok := errors.AsType[*InputError](err); !ok || key != "" {
			t.Errorf("%s: got the key %q and the error %v, want an *InputError", name, key, err)
		} else if !strings.Contains(err.Error(), test.want) {
			t.Errorf("%s: got %q, want it to contain %q", name, err, test.want)
		}
	}
}

func encoded(t *testing.T, encode func() (encoding, error)) encoding {
	t.Helper()

	e, err := encode()
	if err != nil {
		t.Fatal(err)
	}

	return e
}

// The inputs are tiny, so that many are alike and equal ones come up too. The bytes
// are compared, because two hashes would differ whatever is wrong with them.
func TestRandomInputs(t *testing.T) {
	t.Parallel()

	const rounds = 5_000

	seed := rand.Uint64() //nolint:gosec // Nothing here is secret.
	t.Logf("seed %d", seed)

	random := rand.New(rand.NewPCG(seed, 0)) //nolint:gosec // Nothing here is secret.
	inputs := map[string]any{}
	repeated := 0

	for range rounds {
		for _, made := range randomParts(random) {
			e := encoded(t, made.encode)

			if again := encoded(t, made.shuffled); !bytes.Equal(e, again) {
				t.Fatalf("%#v in another order gives %q and not %q", made.sorted, again, e)
			}

			other, found := inputs[string(e)]
			if found && !reflect.DeepEqual(other, made.sorted) {
				t.Fatalf("two inputs give %q: %#v and %#v", e, other, made.sorted)
			}

			if found {
				repeated++
			}

			inputs[string(e)] = made.sorted
		}
	}

	if repeated == 0 || len(inputs) < rounds/10 {
		t.Errorf("%d different inputs and %d repeated ones show too little", len(inputs), repeated)
	}
}

type randomPart struct {
	// sorted is the input in one order, and the other two encode it in that order
	// and in another one, if the order does not count.
	sorted           any
	encode, shuffled func() (encoding, error)
}

func randomParts(random *rand.Rand) []randomPart {
	definition := &SetupDefinition{"r" + text(random), list(random, text), list(random, text)}
	versions := Versions(list(random, func(*rand.Rand) Version { return Version{"v" + text(random), pick(random, long1, long2)} }))
	machine := Machine{pick(random, "a", "aa", "b"), pick(random, "a", "aa", "b")}

	ids := pick(random, []string{id1, id2}, []string{long1, long2})
	files := Files(named(random, func(name string) File {
		if random.IntN(4) == 0 {
			return File{name, "160000", pick(random, ids...), "", ""}
		}

		mode, kinds := pick(random, "100644", "100755", "120000"), []string{"file", "executable"}
		if mode == "120000" {
			kinds = append(kinds, "link")
		}

		return File{name, mode, pick(random, ids...), pick(random, kinds...), pick(random, ids...)}
	}))
	copied := CopiedFiles(named(random, func(name string) CopiedFile {
		return CopiedFile{name, ContentOf([]byte(text(random))), random.IntN(2) == 0}
	}))
	set := named(random, func(name string) Variable { return Variable{name, SetTo(text(random))} })
	inherited := named(random, func(name string) Variable {
		return Variable{name, pick(random, SetTo(text(random)), NotSet())}
	})

	return []randomPart{
		{definition, definition.encode, definition.encode},
		{versions, versions.encode, versions.encode},
		{machine, machine.encode, machine.encode},
		{files, files.encode, Files(shuffle(random, files)).encode},
		{copied, copied.encode, CopiedFiles(shuffle(random, copied)).encode},
		{Environment{set, inherited}, Environment{set, inherited}.encode, Environment{shuffle(random, set), shuffle(random, inherited)}.encode},
	}
}

func text(random *rand.Rand) string { return pick(random, "", "a", "b", "aa", "ab", "\x00") }

func pick[T any](random *rand.Rand, from ...T) T { return from[random.IntN(len(from))] }

func list[T any](random *rand.Rand, item func(*rand.Rand) T) []T {
	made := make([]T, random.IntN(3))
	for i := range made {
		made[i] = item(random)
	}

	return made
}

// named makes items with different names, in the order of the names.
func named[T any](random *rand.Rand, item func(name string) T) []T {
	made := []T{}

	for _, name := range []string{"A", "a", "aa", "b"} {
		if random.IntN(3) == 0 {
			made = append(made, item(name))
		}
	}

	return made
}

func shuffle[T any](random *rand.Rand, items []T) []T {
	items = slices.Clone(items)
	random.Shuffle(len(items), func(i, j int) { items[i], items[j] = items[j], items[i] })

	return items
}

const (
	secret = "hunter2-value"
	hidden = "hunter2-content"
)

func TestRefusedInputs(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		spoil func(*SetupInput)
		want  string
	}{
		"no command":              {func(i *SetupInput) { i.Definition.Run = "" }, "setup has no command"},
		"no files gathered":       {func(i *SetupInput) { i.Files = nil }, "2 patterns in setup.files and 0 files"},
		"files without a pattern": {func(i *SetupInput) { i.Definition.Files = nil }, "0 patterns in setup.files and 2 files"},
		"file without a path":     {func(i *SetupInput) { i.Files[0].Path = "" }, "a file has no name"},
		"file given twice":        {func(i *SetupInput) { i.Files = append(i.Files, i.Files[0]) }, `the file "yarn.lock" is given twice`},
		"file without an id":      {func(i *SetupInput) { i.Files[0].Hash = "" }, `the file "yarn.lock" has no full object id`},
		"short id":                {func(i *SetupInput) { i.Files[0].Hash = id1[:39] }, "no full object id"},
		"ids of two kinds":        {func(i *SetupInput) { i.Files[0].Hash = long1 }, `the files "a.lock" and "yarn.lock" have object ids of two kinds`},
		"id in capitals":          {func(i *SetupInput) { i.Files[0].Hash = strings.ToUpper(id1) }, "no full object id"},
		"content forgotten":       {func(i *SetupInput) { i.Files[0].Written = "" }, `the file "yarn.lock" has no full hash of its content in the clean copy`},
		"content of a program":    {func(i *SetupInput) { i.Files[1].Written = "" }, `the file "a.lock" has no full hash of its content`},
		"content in other digits": {func(i *SetupInput) { i.Files[0].Written = strings.Repeat("g", 40) }, "no full hash of its content"},
		"content of a link":       {func(i *SetupInput) { i.Files[0].Mode, i.Files[0].Written = "120000", "" }, "no full hash of its content"},
		"content of zeros":        {func(i *SetupInput) { i.Files[0].Written = strings.Repeat("0", 40) }, "no full hash of its content"},
		"content cut short":       {func(i *SetupInput) { i.Files[0].Written = id1[:39] }, "no full hash of its content"},
		"content of another kind": {func(i *SetupInput) { i.Files[0].Written = long1 }, "no full hash of its content"},
		"content of a submodule":  {func(i *SetupInput) { i.Files[0].Mode, i.Files[0].Kind = "160000", "" }, `the submodule "yarn.lock" has a hash of its content`},
		"kind forgotten":          {func(i *SetupInput) { i.Files[0].Kind = "" }, `the file "yarn.lock" with the mode 100644 is of the kind ""`},
		"unknown kind":            {func(i *SetupInput) { i.Files[0].Kind = "folder" }, `of the kind "folder"`},
		"unknown for a submodule": {func(i *SetupInput) { i.Files[0].Mode, i.Files[0].Kind, i.Files[0].Written = "160000", "folder", "" }, `of the kind "folder"`},
		"link for a file":         {func(i *SetupInput) { i.Files[0].Kind = "link" }, `of the kind "link"`},
		"link for a program":      {func(i *SetupInput) { i.Files[1].Kind = "link" }, `mode 100755 is of the kind "link"`},
		"kind of a link lost":     {func(i *SetupInput) { i.Files[0].Mode, i.Files[0].Kind = "120000", "" }, `mode 120000 is of the kind ""`},
		"file for a submodule":    {func(i *SetupInput) { i.Files[0].Mode, i.Files[0].Written = "160000", "" }, `mode 160000 is of the kind "file"`},
		"program for a submodule": {func(i *SetupInput) { i.Files[1].Mode, i.Files[1].Written = "160000", "" }, `mode 160000 is of the kind "executable"`},
		"folder":                  {func(i *SetupInput) { i.Files[0].Mode = "040000" }, `has the mode "040000"`},
		"file without a mode":     {func(i *SetupInput) { i.Files[0].Mode = "" }, `has the mode ""`},
		"version without a text":  {func(i *SetupInput) { i.Versions[1].Command = "" }, "versions command 2 has no text"},
		"version without a hash":  {func(i *SetupInput) { i.Versions[1].Output = "" }, "versions command 2 has no text or no hash"},
		"output and not its hash": {func(i *SetupInput) { i.Versions[0].Output = "v24.1.0\n" }, "versions command 1"},
		"no operating system":     {func(i *SetupInput) { i.Machine.OS = "" }, "is missing"},
		"no processor type":       {func(i *SetupInput) { i.Machine.Arch = "" }, "is missing"},
		"variable without a name": {func(i *SetupInput) { i.Environment.Set[0].Name = "" }, "a variable has no name"},
		"value in a name":         {func(i *SetupInput) { i.Environment.Set[0].Name = "A=" + secret }, `the name of a variable in env.set contains "="`},
		"value in two names": {func(i *SetupInput) {
			i.Environment.Inherited[0].Name, i.Environment.Inherited[1].Name = "A="+secret, "A="+secret
		}, `the name of a variable in env.inherit contains "="`},
		"variable given twice":       {func(i *SetupInput) { i.Environment.Set[1].Name = "NODE_ENV" }, `the variable "NODE_ENV" is given twice`},
		"value forgotten":            {func(i *SetupInput) { i.Environment.Set[0].Value = Value{} }, `"NODE_ENV" in env.set has no value`},
		"inherited value forgotten":  {func(i *SetupInput) { i.Environment.Inherited[0].Value = Value{} }, `"REGION" in env.inherit has no value`},
		"env.set that is not set":    {func(i *SetupInput) { i.Environment.Set[0].Value = NotSet() }, `"NODE_ENV" in env.set has no value`},
		"copied file without a path": {func(i *SetupInput) { i.Copied[0].Path = "" }, "a `copy` file has no name"},
		"copied file given twice":    {func(i *SetupInput) { i.Copied[1].Path = ".env" }, "the `copy` file \".env\" is given twice"},
		"copied file not read":       {func(i *SetupInput) { i.Copied[0].Content = Content{} }, "the content of the `copy` file \".env\" is missing"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			input := withSecrets()
			test.spoil(input)

			setup, err := OfSetup(input)
			if setup != (Setup{}) {
				t.Error("there is a fingerprint")
			}

			if _, ok := errors.AsType[*InputError](err); !ok {
				t.Fatalf("got the error %v, want an *InputError", err)
			}

			if !strings.Contains(err.Error(), test.want) || !strings.Contains(err.Error(), "please report it") {
				t.Errorf("got %q, want it to contain %q and what to do", err, test.want)
			}

			requireNoSecret(t, err.Error())
		})
	}
}

func withSecrets() *SetupInput {
	input := example()
	for _, variables := range [][]Variable{input.Environment.Set, input.Environment.Inherited} {
		for i := range variables {
			variables[i].Value = SetTo(secret)
		}
	}

	for i := range input.Copied {
		input.Copied[i].Content = ContentOf([]byte(hidden))
	}

	return input
}

func requireNoSecret(t *testing.T, shown string) {
	t.Helper()

	sum := sha256.Sum256([]byte(hidden))
	start, bare := sum[:4], []byte("hunter2")

	for _, text := range []string{
		"hunter2", hex.EncodeToString(bare), fmt.Sprintf("%d", bare), string(start),
		hex.EncodeToString(start), strings.Trim(fmt.Sprintf("%d", start), "[]"), strings.TrimSuffix(fmt.Sprintf("%#v", start), "}")[len("[]byte{"):],
	} {
		if strings.Contains(strings.ToLower(shown), strings.ToLower(text)) {
			t.Errorf("%q shows a secret, or a hash of one, as %q", shown, text)
		}
	}
}

func TestInputNeverShowsASecret(t *testing.T) {
	t.Parallel()

	input := withSecrets()

	// fmt calls no method on what is in an unexported field.
	inside := struct{ input SetupInput }{*input}

	for _, verb := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d"} {
		for _, value := range []any{input, *input, inside, &inside, input.Environment.Set, input.Environment.Set[0].Value, input.Copied, input.Copied[0].Content} {
			requireNoSecret(t, fmt.Sprintf(verb, value))
		}
	}

	var log bytes.Buffer

	slog.New(slog.NewTextHandler(&log, nil)).Info("input", "input", input)
	slog.New(slog.NewJSONHandler(&log, nil)).Info("input", "input", input)
	requireNoSecret(t, log.String())

	if !strings.Contains(log.String(), "NODE_ENV") {
		t.Errorf("the input is not in %q", log.String())
	}
}
