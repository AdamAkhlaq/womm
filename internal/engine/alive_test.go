package engine

import (
	"context"
	"os"
	"slices"
	"testing"

	"github.com/AdamAkhlaq/womm/internal/command"
)

// A command without the file would not be found after womm was killed.
func TestEveryCommandGetsTheFile(t *testing.T) {
	t.Parallel()

	f := setUp(t, whole("true", "true", "true", "true"))
	f.Alive = os.Stdin
	f.Config.Checks[0].UsesGit = true
	f.Config.Parallel = new(1)

	var given []*os.File

	f.execute = func(ctx context.Context, c command.Command) command.Result {
		given = append(given, c.Alive)
		c.Alive = nil

		return command.Run(ctx, c)
	}

	record := f.run(t.Context())
	if want := slices.Repeat([]*os.File{os.Stdin}, len(all(record))); record.Verdict() != RunPassed || !slices.Equal(given, want) {
		t.Errorf("the verdict is %v, and the commands got %v, want %v", record.Verdict(), given, want)
	}
}
