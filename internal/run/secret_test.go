package run

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/clean"
	"github.com/AdamAkhlaq/womm/internal/copyfiles"
	"github.com/AdamAkhlaq/womm/internal/runlog"
)

func TestSecretsAreNotPrinted(t *testing.T) {
	t.Parallel()

	const value = "hush-hush"

	files := keepSecret([]copyfiles.File{{Path: "a.env", Content: []byte(value)}})
	private := hidden(func() clean.Private { return clean.Private{CopyFiles: files()} })

	if string(files()["a.env"]) != value || string(private().CopyFiles["a.env"]) != value {
		t.Fatal("the content is not kept")
	}

	kept := (&Subject{hidden: private, newCleaner: clean.New}).keepOutputs(t.Context(), runlog.Run{})

	forms := []string{value}
	for _, format := range []string{"%v", "%x", "%X", "%q"} {
		forms = append(forms, strings.Trim(fmt.Sprintf(format, []byte(value)), "[]"))
	}
	// As %#v and JSON have bytes.
	forms = append(forms, "0x68, 0x75", "aHVzaC1odXNo")

	for name, holder := range map[string]any{
		"files": files, "private": private,
		"prepared": prepared{secrets: files}, "pointer to prepared": &prepared{secrets: files},
		"Subject": Subject{hidden: private, output: kept}, "pointer to Subject": &Subject{hidden: private, output: kept},
		"list": []any{files, private, kept}, "exported": struct{ A, B, C any }{files, private, kept},
	} {
		var shown []string

		for _, format := range []string{"%v", "%+v", "%#v", "%s", "%q", "%x", "%X", "%d", "%T"} {
			text := fmt.Sprintf(format, holder)
			shown = append(shown, text, fmt.Errorf("it failed: %w", errors.New(text)).Error())
		}

		encoded, err := json.Marshal(holder)
		shown = append(shown, string(encoded), fmt.Sprint(err))

		for _, text := range shown {
			for _, form := range forms {
				if strings.Contains(text, form) {
					t.Errorf("%s shows the content: %s", name, text)
				}
			}
		}
	}
}

func TestHomeOf(t *testing.T) {
	t.Parallel()

	for want, environ := range map[string][]string{
		"/last": {"HOME=/first", "HOME=/last", "OTHER_HOME=/other"},
		"":      {"HOME=/first", "HOME="},
	} {
		if got := homeOf(environ); got != want {
			t.Errorf("homeOf(%q) = %q, want %q", environ, got, want)
		}
	}

	if got := homeOf([]string{"HOME=relative"}); got != "" {
		t.Errorf("homeOf of a relative path = %q, want nothing", got)
	}
}
