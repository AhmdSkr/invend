// Command css fetches the pinned CSS toolchain and compiles the committed
// stylesheet with it, so nobody installs Node or fetches anything by hand.
//
// Usage: go run ./internal/tools/css fetch|build|check [-in file] [-out file]
//
//	fetch  puts Tailwind and daisyUI in .css-tools/, each verified by checksum
//	build  compiles the stylesheet into the committed app.css
//	check  fails if the committed app.css differs from a fresh build
package main

import (
	"bytes"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/AhmdSkr/invend/internal/tools/runner"
)

const (
	logPath  = "dist/css.log"
	toolsDir = ".css-tools"
	// Relative to the module root, as -in and -out are unless absolute.
	inputCSS  = "internal/web/style/input.css"
	outputCSS = "internal/web/static/app.css"
	// What a stale stylesheet is fixed with, named by check.
	fixCommand = "make css"
)

var errUsage = errors.New("usage: go run ./internal/tools/css fetch|build|check [-in file] [-out file]")

func main() {
	os.Exit(runner.Main(logPath, func(ctx context.Context, root string, out io.Writer) error {
		return run(ctx, root, out, os.Args[1:])
	}))
}

func run(ctx context.Context, root string, out io.Writer, args []string) error {
	if len(args) == 0 {
		return errUsage
	}
	flags := flag.NewFlagSet(args[0], flag.ContinueOnError)
	flags.SetOutput(out)
	in := flags.String("in", inputCSS, "stylesheet source")
	dst := flags.String("out", outputCSS, "compiled stylesheet: written by build, compared by check")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return errUsage
	}
	input, output := fromRoot(root, *in), fromRoot(root, *dst)

	tools := newToolchain(filepath.Join(root, toolsDir), out)
	switch args[0] {
	case "fetch":
		_, err := tools.fetch(ctx)
		return err
	case "build":
		tailwind, err := tools.fetch(ctx)
		if err != nil {
			return err
		}
		return build(ctx, root, out, tailwind, input, output)
	case "check":
		tailwind, err := tools.fetch(ctx)
		if err != nil {
			return err
		}
		return check(ctx, root, out, tailwind, input, output)
	default:
		return errUsage
	}
}

func fromRoot(root, name string) string {
	if filepath.IsAbs(name) {
		return name
	}
	return filepath.Join(root, filepath.FromSlash(name))
}

// compile runs from the module root because Tailwind looks for the class names
// it keeps in the files around where it runs.
func compile(ctx context.Context, root string, out io.Writer, tailwind, input, output string) error {
	return runner.Run(ctx, out, root, tailwind, "-i", input, "-o", output, "--minify")
}

func build(ctx context.Context, root string, out io.Writer, tailwind, input, output string) error {
	if err := compile(ctx, root, out, tailwind, input, output); err != nil {
		return err
	}
	info, err := os.Stat(output)
	if err != nil {
		return fmt.Errorf("compiled stylesheet: %w", err)
	}
	fmt.Fprintf(out, "wrote %s (%d bytes)\n", output, info.Size())
	return nil
}

func check(ctx context.Context, root string, out io.Writer, tailwind, input, committed string) error {
	tmp, err := os.MkdirTemp("", "invend-css-*")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)

	built := filepath.Join(tmp, "app.css")
	if err := compile(ctx, root, out, tailwind, input, built); err != nil {
		return err
	}
	fresh, err := os.ReadFile(built)
	if err != nil {
		return fmt.Errorf("compiled stylesheet: %w", err)
	}
	old, err := os.ReadFile(committed)
	if err != nil {
		return fmt.Errorf("committed stylesheet: %w; run `%s` and commit it", err, fixCommand)
	}
	if err := compare(fresh, old, committed); err != nil {
		return err
	}
	fmt.Fprintln(out, committed, "is up to date")
	return nil
}

// compare reports whether the committed stylesheet matches a fresh build.
func compare(fresh, committed []byte, name string) error {
	if bytes.Equal(fresh, committed) {
		return nil
	}
	return fmt.Errorf("%s is stale: a fresh build is %d bytes, the committed file %d; run `%s` and commit it",
		name, len(fresh), len(committed), fixCommand)
}
