package fingerprint

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/AdamAkhlaq/womm/internal/config"
)

// exampleCheck has everything that example has, and a list in the order in which it
// is hashed only if its order counts.
func exampleCheck(t *testing.T) *CheckInput {
	t.Helper()

	input := example()
	setup := setupOf(t, input)

	return &CheckInput{
		Definition: CheckDefinition{
			Run: "npm test", Dir: "web", Timeout: 30 * time.Minute, UsesGit: true, Commit: id1, History: ShallowHistory([]byte(id2 + "\n" + id1 + "\n")),
			Needs:  []Need{{"types", madeBy("types")}, {"build", madeBy("build")}},
			Before: []string{"make up", "make wait"}, After: []string{"make down", "make clean"}, Ports: []string{"web", "db"},
		},
		Files: input.Files, Setup: WithSetup(&setup),
		Versions: input.Versions, Machine: input.Machine, Environment: input.Environment, Copied: input.Copied,
	}
}

func smallestCheck() *CheckInput {
	return &CheckInput{
		Definition: CheckDefinition{Run: "make", Timeout: time.Second}, Files: Files{}, Setup: NoSetup(),
		Machine: Machine{OS: "darwin", Arch: "arm64"},
	}
}

// madeBy stands for the fingerprint of another check.
func madeBy(text string) Fingerprint {
	e := newEncoding("test")
	e.text(text)

	return e.fingerprint()
}

func checkOf(t *testing.T, input *CheckInput) Check {
	t.Helper()

	check, err := OfCheck(input)
	if err != nil {
		t.Fatal(err)
	}

	return check
}

// As for TestGoldenValues: raise formatVersion together with these values, and never
// change them alone.
func TestGoldenChecks(t *testing.T) {
	t.Parallel()

	long := exampleCheck(t)
	long.Definition.Run = manyBytes("x")
	long.Definition.Commit, long.Definition.History = long1, WholeHistory()
	long.Files = Files{{"yarn.lock", "120000", long1, "link", long3}, {"lib", "160000", long2, "", ""}}

	for name, test := range map[string]struct {
		input *CheckInput
		want  string
	}{
		"smallest":       {smallestCheck(), "883efcd8cabcc9a85ba18c51db65528a2ebe3e08c877601b048b48e530a61600"},
		"example":        {exampleCheck(t), "ee1f237a124fdbfd3f335c92eb8f0c6d33ab0ebed5367670a7431de2c92c6a57"},
		"SHA-256 object": {long, "f58aa7b68c5c178991280d591dd5b124306b57354ae8f51e066190253c62ee9a"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := checkOf(t, test.input).Fingerprint.String(); got != test.want {
				t.Errorf("got %s, want %s", got, test.want)
			}
		})
	}
}

// checkChange is one difference from exampleCheck. It belongs to a field of CheckInput
// and shows in one part of Check.
type checkChange struct {
	name, field, part string
	make              func(*CheckInput)
}

func checkChanges() []checkChange {
	list := []checkChange{
		{"command", "Definition.Run", "Definition", func(i *CheckInput) { i.Definition.Run = "npm test " }},
		{"folder", "Definition.Dir", "Definition", func(i *CheckInput) { i.Definition.Dir = "Web" }},
		{"no folder", "Definition.Dir", "Definition", func(i *CheckInput) { i.Definition.Dir = "" }},
		{"timeout", "Definition.Timeout", "Definition", func(i *CheckInput) { i.Definition.Timeout++ }},
		{"shorter timeout", "Definition.Timeout", "Definition", func(i *CheckInput) { i.Definition.Timeout = time.Minute }},
		{"no git", "Definition.UsesGit", "Definition", func(i *CheckInput) {
			i.Definition.UsesGit, i.Definition.Commit, i.Definition.History = false, "", History{}
		}},
		{"commit", "Definition.Commit", "Definition", func(i *CheckInput) { i.Definition.Commit = id2 }},
		{"longer commit", "Definition.Commit", "Definition", func(i *CheckInput) { i.Definition.Commit = long1 }},
		{"whole history", "Definition.History", "Definition", func(i *CheckInput) { i.Definition.History = WholeHistory() }},
		{"history that ends nowhere", "Definition.History", "Definition", func(i *CheckInput) { i.Definition.History = ShallowHistory(nil) }},
		{"history that ends elsewhere", "Definition.History", "Definition", func(i *CheckInput) { i.Definition.History = ShallowHistory([]byte(id2 + "\n" + id2 + "\n")) }},
		{"history with one end less", "Definition.History", "Definition", func(i *CheckInput) { i.Definition.History = ShallowHistory([]byte(id1 + "\n")) }},
		{"need renamed", "Definition.Needs.Name", "Definition", func(i *CheckInput) { i.Definition.Needs[0].Name = "Types" }},
		{"need changed", "Definition.Needs.Fingerprint", "Definition", func(i *CheckInput) { i.Definition.Needs[0].Fingerprint = madeBy("other") }},
		{"needs swapped", "Definition.Needs.Fingerprint", "Definition", func(i *CheckInput) {
			needs := i.Definition.Needs
			needs[0].Name, needs[1].Name = needs[1].Name, needs[0].Name
		}},
		{"one need less", "Definition.Needs.Name", "Definition", func(i *CheckInput) { i.Definition.Needs = i.Definition.Needs[:1] }},
		{"before", "Definition.Before", "Definition", func(i *CheckInput) { i.Definition.Before[0] = "make UP" }},
		{"order of before", "Definition.Before", "Definition", func(i *CheckInput) { slices.Reverse(i.Definition.Before) }},
		{"no before", "Definition.Before", "Definition", func(i *CheckInput) { i.Definition.Before = nil }},
		{"after", "Definition.After", "Definition", func(i *CheckInput) { i.Definition.After[0] = "make DOWN" }},
		{"order of after", "Definition.After", "Definition", func(i *CheckInput) { slices.Reverse(i.Definition.After) }},
		{"no after", "Definition.After", "Definition", func(i *CheckInput) { i.Definition.After = nil }},
		{"port renamed", "Definition.Ports", "Definition", func(i *CheckInput) { i.Definition.Ports[0] = "web2" }},
		{"one port less", "Definition.Ports", "Definition", func(i *CheckInput) { i.Definition.Ports = i.Definition.Ports[:1] }},

		{"no files", "Files.Path", "Files", func(i *CheckInput) { i.Files = Files{} }},
		{"setup", "Setup", "Setup", func(i *CheckInput) { i.Setup = CheckSetup{made: madeBy("setup")} }},
		{"no setup", "Setup", "Setup", func(i *CheckInput) { i.Setup = NoSetup() }},
	}

	// What a check has in common with a setup changes in the same ways.
	for _, c := range changes() {
		if c.part == "Definition" {
			continue
		}

		list = append(list, checkChange{c.name, c.field, c.part, func(i *CheckInput) {
			same := &SetupInput{Files: i.Files, Versions: i.Versions, Machine: i.Machine, Environment: i.Environment, Copied: i.Copied}
			c.make(same)
			i.Files, i.Versions, i.Machine, i.Environment, i.Copied = same.Files, same.Versions, same.Machine, same.Environment, same.Copied
		}})
	}

	return list
}

func TestEachChangeOfACheckShowsInItsPartOnly(t *testing.T) {
	t.Parallel()

	before := checkOf(t, exampleCheck(t))
	seen := map[Fingerprint]string{before.Fingerprint: "no change"}

	for _, c := range checkChanges() {
		input := exampleCheck(t)
		c.make(input)

		after := checkOf(t, input)
		if other, found := seen[after.Fingerprint]; found {
			t.Errorf("%s: the fingerprint is the same as for %s", c.name, other)
		}

		seen[after.Fingerprint] = c.name

		for part := range reflect.TypeFor[Check]().Fields() {
			was, is := reflect.ValueOf(before).FieldByIndex(part.Index), reflect.ValueOf(after).FieldByIndex(part.Index)
			if changed, want := !was.Equal(is), part.Name == c.part || part.Name == "Fingerprint"; changed != want {
				t.Errorf("%s: %s changed: %t, want %t", c.name, part.Name, changed, want)
			}
		}
	}
}

// The list is written out, so that nothing gets a place in the fingerprint unnoticed.
// The name of the check, advisory, env.inherit_untracked, the repository's name and
// location and the bytes of womm.yml have none.
func TestWhatACheckCovers(t *testing.T) {
	t.Parallel()

	want := []string{
		"Definition.Run", "Definition.Dir", "Definition.Timeout", "Definition.UsesGit", "Definition.Commit", "Definition.History",
		"Definition.Needs.Name", "Definition.Needs.Fingerprint", "Definition.Before", "Definition.After", "Definition.Ports",
		"Files.Path", "Files.Mode", "Files.Hash", "Files.Kind", "Files.Written", "Setup",
		"Versions.Command", "Versions.Output", "Machine.OS", "Machine.Arch",
		"Environment.Set.Name", "Environment.Set.Value", "Environment.Inherited.Name", "Environment.Inherited.Value",
		"Copied.Path", "Copied.Content", "Copied.Executable",
	}

	got := leaves(reflect.TypeFor[CheckInput](), "")
	if !slices.Equal(got, want) {
		t.Errorf("a check covers %q, want %q", got, want)
	}

	changed := map[string]bool{}
	for _, c := range checkChanges() {
		changed[c.field] = true
	}

	for _, field := range got {
		if !changed[field] {
			t.Errorf("nothing changes the field %s", field)
		}
	}
}

// A setting that is added to womm.yml must be hashed or be left out on purpose. The
// patterns of a check are left out because the files that they select are hashed.
func TestEachSettingIsDecidedForACheck(t *testing.T) {
	t.Parallel()

	for _, test := range []struct {
		settings  reflect.Type
		hashed    []string
		notHashed []string
	}{
		{reflect.TypeFor[config.Check](), []string{"Run", "Dir", "Timeout", "UsesGit", "Needs"}, []string{"Name", "Files", "Advisory", "MaxAge"}},
		{
			reflect.TypeFor[config.Config](),
			[]string{"Copy", "Env", "Versions", "Ports", "Setup", "Before", "After", "Checks"},
			[]string{"Version", "Requires", "RequiresUnchecked", "Base", "Parallel", "MaxAge", "Repo", "Comment"},
		},
	} {
		for field := range test.settings.Fields() {
			if !slices.Contains(slices.Concat(test.hashed, test.notHashed), field.Name) {
				t.Errorf("%s.%s is new: decide whether the fingerprint of a check covers it, and say so in the note", test.settings, field.Name)
			}
		}
	}
}

func TestOrderOfTheCallerDoesNotCountForACheck(t *testing.T) {
	t.Parallel()

	input := exampleCheck(t)
	slices.Reverse(input.Definition.Needs)
	slices.Reverse(input.Definition.Ports)
	input.Definition.History = ShallowHistory([]byte(id1 + "\n" + id2 + "\n"))

	slices.Reverse(input.Files)
	slices.Reverse(input.Environment.Set)
	slices.Reverse(input.Environment.Inherited)
	slices.Reverse(input.Copied)

	if got, want := checkOf(t, input), checkOf(t, exampleCheck(t)); got != want {
		t.Errorf("got %v, want %v", got, want)
	}
}

func TestInputOfACheckIsNotChanged(t *testing.T) {
	t.Parallel()

	input := exampleCheck(t)
	checkOf(t, input)

	if want := exampleCheck(t); !reflect.DeepEqual(input, want) {
		t.Errorf("got %v, want %v", input, want)
	}
}

func TestChecksThatLookAlike(t *testing.T) {
	t.Parallel()

	definition := func(change func(*CheckDefinition)) encoding {
		made := CheckDefinition{Run: "r", Timeout: time.Second}
		change(&made)

		return encoded(t, made.encode)
	}

	for name, pair := range map[string][2]encoding{
		"text moved from command to folder": {definition(func(d *CheckDefinition) { d.Run, d.Dir = "ra", "b" }), definition(func(d *CheckDefinition) { d.Run, d.Dir = "r", "ab" })},
		"command moved to after":            {definition(func(d *CheckDefinition) { d.Before = []string{"a"} }), definition(func(d *CheckDefinition) { d.After = []string{"a"} })},
		"command moved between the two":     {definition(func(d *CheckDefinition) { d.Before, d.After = []string{"a", "b"}, []string{"c"} }), definition(func(d *CheckDefinition) { d.Before, d.After = []string{"a"}, []string{"b", "c"} })},
		"after or a port":                   {definition(func(d *CheckDefinition) { d.After = []string{"a"} }), definition(func(d *CheckDefinition) { d.Ports = []string{"a"} })},
		"text moved between commands":       {definition(func(d *CheckDefinition) { d.Before = []string{"ab", "c"} }), definition(func(d *CheckDefinition) { d.Before = []string{"a", "bc"} })},
		"one command or two":                {definition(func(d *CheckDefinition) { d.Before = []string{"ab"} }), definition(func(d *CheckDefinition) { d.Before = []string{"a", "b"} })},
	} {
		if bytes.Equal(pair[0], pair[1]) {
			t.Errorf("%s: both give %q", name, pair[0])
		}
	}
}

// Whatever is hashed starts with its label, so if these differ, no part of a check can
// be taken for another one, for a part of a setup or for a whole.
func TestEachKindOfTextHasItsLabel(t *testing.T) {
	t.Parallel()

	input, setup := exampleCheck(t), example()
	owners := map[string]string{"check": "Check", "setup": "Setup", "setup cache": "CacheKey"}

	for name, encode := range map[string]func() (encoding, error){
		"Check.Definition": input.Definition.encode, "Check.Setup": input.Setup.encode, "Setup.Definition": setup.Definition.encode,
		"Files": input.Files.encode, "Versions": input.Versions.encode, "Machine": input.Machine.encode,
		"Environment": input.Environment.encode, "Copied": input.Copied.encode,
	} {
		e := encoded(t, encode)

		// The word and the version come first.
		rest := e[8+len("womm")+8:]
		label := string(rest[8 : 8+int(rest[7])])

		if other, found := owners[label]; found {
			t.Errorf("%s and %s have the label %q", name, other, label)
		}

		owners[label] = name
	}

	made, whole := setupOf(t, setup), checkOf(t, input)
	if whole.Fingerprint == made.Fingerprint || whole.Setup == made.Fingerprint || whole.Definition == made.Definition {
		t.Error("a check has a fingerprint of its setup")
	}
}

// See TestRandomInputs.
func TestRandomCheckDefinitions(t *testing.T) {
	t.Parallel()

	const rounds = 20_000

	random := rand.New(rand.NewPCG(1, 2)) //nolint:gosec // Nothing here is secret.
	inputs := map[string]any{}
	repeated := 0

	command := func(random *rand.Rand) string { return pick(random, "a", "b", "aa", "ab") }

	for range rounds {
		made := CheckDefinition{
			Run: command(random), Dir: text(random), Timeout: pick(random, time.Duration(1), 256),
			Before: list(random, command), After: list(random, command),
			Needs: named(random, func(name string) Need { return Need{name, madeBy(text(random))} }),
			Ports: named(random, func(name string) string { return name }),
		}
		if random.IntN(2) == 0 {
			made.UsesGit, made.Commit = true, pick(random, id1, id2, long1)
			made.History = pick(random, WholeHistory(), ShallowHistory(nil), ShallowHistory([]byte(id1)))
		}

		// Most of the time only two lists are left, so that equal ones come up.
		if random.IntN(4) > 0 {
			made.Run, made.Dir, made.Timeout, made.UsesGit, made.Commit, made.History = "a", "", 1, false, "", History{}
			if random.IntN(2) == 0 {
				made.Needs, made.Ports = []Need{}, []string{}
			} else {
				made.Before, made.After = []string{}, []string{}
			}
		}

		e := encoded(t, made.encode)

		again := made
		again.Needs, again.Ports = shuffle(random, made.Needs), shuffle(random, made.Ports)

		if other := encoded(t, again.encode); !bytes.Equal(e, other) {
			t.Fatalf("%#v in another order gives %q and not %q", made, other, e)
		}

		if other, found := inputs[string(e)]; found {
			repeated++

			if !reflect.DeepEqual(other, made) {
				t.Fatalf("two definitions give %q: %#v and %#v", e, other, made)
			}
		}

		inputs[string(e)] = made
	}

	if repeated < rounds/10 || len(inputs) < rounds/10 {
		t.Errorf("%d different definitions and %d repeated ones show too little", len(inputs), repeated)
	}
}

func TestRefusedChecks(t *testing.T) {
	t.Parallel()

	for name, test := range map[string]struct {
		spoil func(*CheckInput)
		want  string
	}{
		"no command":             {func(i *CheckInput) { i.Definition.Run = "" }, "the check has no command"},
		"no timeout":             {func(i *CheckInput) { i.Definition.Timeout = 0 }, "the timeout 0s, which is not above zero"},
		"timeout below zero":     {func(i *CheckInput) { i.Definition.Timeout = -1 }, "is not above zero"},
		"commit without git":     {func(i *CheckInput) { i.Definition.UsesGit = false }, "does not use git, but there is a commit"},
		"history without git":    {func(i *CheckInput) { i.Definition.UsesGit, i.Definition.Commit = false, "" }, "does not use git, but something is said about the history"},
		"history forgotten":      {func(i *CheckInput) { i.Definition.History = History{} }, "nobody said how much of the history there is"},
		"git without a commit":   {func(i *CheckInput) { i.Definition.Commit = "" }, `"" is not the full hash of a commit`},
		"short commit":           {func(i *CheckInput) { i.Definition.Commit = id1[:39] }, "is not the full hash of a commit"},
		"name of a branch":       {func(i *CheckInput) { i.Definition.Commit = "HEAD" }, `"HEAD" is not the full hash of a commit`},
		"commit of zeros":        {func(i *CheckInput) { i.Definition.Commit = strings.Repeat("0", 40) }, "is not the full hash of a commit"},
		"need without a name":    {func(i *CheckInput) { i.Definition.Needs[0].Name = "" }, "a needed check has no name"},
		"need given twice":       {func(i *CheckInput) { i.Definition.Needs[0].Name = "build" }, `the needed check "build" is given twice`},
		"need not fingerprinted": {func(i *CheckInput) { i.Definition.Needs[0].Fingerprint = Fingerprint{} }, `the needed check "types" has no fingerprint`},
		"empty before":           {func(i *CheckInput) { i.Definition.Before[1] = "" }, "a before or after command has no text"},
		"empty after":            {func(i *CheckInput) { i.Definition.After[1] = "" }, "a before or after command has no text"},
		"port without a name":    {func(i *CheckInput) { i.Definition.Ports[0] = "" }, "a port has no name"},
		"port given twice":       {func(i *CheckInput) { i.Definition.Ports[0] = "db" }, `the port "db" is given twice`},
		"no files gathered":      {func(i *CheckInput) { i.Files = nil }, "nobody said which files the check depends on"},
		"content of a file":      {func(i *CheckInput) { i.Files[0].Written = "" }, `the file "yarn.lock" has no full hash of its content`},
		"setup forgotten":        {func(i *CheckInput) { i.Setup = CheckSetup{} }, "the fingerprint of the setup is missing"},
		"setup that never was":   {func(i *CheckInput) { i.Setup = WithSetup(&Setup{}) }, "the fingerprint of the setup is missing"},
		"version without a hash": {func(i *CheckInput) { i.Versions[1].Output = "" }, "versions command 2"},
		"no operating system":    {func(i *CheckInput) { i.Machine.OS = "" }, "is missing"},
		"value forgotten":        {func(i *CheckInput) { i.Environment.Set[0].Value = Value{} }, `"NODE_ENV" in env.set has no value`},
		"value in a name":        {func(i *CheckInput) { i.Environment.Set[0].Name = "A=" + secret }, `the name of a variable in env.set contains "="`},
		"copied file not read":   {func(i *CheckInput) { i.Copied[0].Content = Content{} }, "the content of the `copy` file \".env\" is missing"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			input, secrets := exampleCheck(t), withSecrets()
			input.Environment, input.Copied = secrets.Environment, secrets.Copied
			requireNoSecret(t, fmt.Sprintf("%v %+v %#v", input, input, input))
			test.spoil(input)

			check, err := OfCheck(input)
			if check != (Check{}) {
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

// One fingerprint in 256 starts like the zero value.
func TestFingerprintThatStartsWithZeros(t *testing.T) {
	t.Parallel()

	input := example()

	var setup Setup
	for i := 0; i == 0 || setup.Fingerprint.sum[0] != 0; i++ {
		input.Definition.Run = "make " + strconv.Itoa(i)
		setup = setupOf(t, input)
	}

	made := setup.Fingerprint
	if made.IsZero() || !strings.HasPrefix(made.String(), "00") {
		t.Errorf("%s counts as none: %t", made, made.IsZero())
	}

	if read, err := Parse(made.String()); err != nil || read != made {
		t.Errorf("read %s and the error %v, want %s", read, err, made)
	}

	if _, err := json.Marshal(setup); err != nil {
		t.Error(err)
	}

	if _, err := setup.CacheKey("/copies/a"); err != nil {
		t.Error(err)
	}

	check := exampleCheck(t)
	check.Setup = WithSetup(&setup)
	check.Definition.Needs[0].Fingerprint = made

	if with := checkOf(t, check); with.Setup == checkOf(t, exampleCheck(t)).Setup {
		t.Error("the setup does not count")
	}
}
