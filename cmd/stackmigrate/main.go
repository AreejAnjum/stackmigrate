// Command stackmigrate assesses an AWS Terraform setup for a move to STACKIT
// and generates a first version of the STACKIT OpenTofu code.
//
//	terraform plan -out plan.bin && terraform show -json plan.bin > plan.json
//	stackmigrate assess plan.json
//	stackmigrate generate -out stackit/ plan.json
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/AreejAnjum/stackmigrate/internal/generate"
	"github.com/AreejAnjum/stackmigrate/internal/mapping"
	"github.com/AreejAnjum/stackmigrate/internal/report"
	"github.com/AreejAnjum/stackmigrate/internal/tfplan"
)

var version = "dev"

const usage = `stackmigrate maps an AWS Terraform plan onto STACKIT.

Usage:
  stackmigrate assess   [-format text|markdown|json] [-min-readiness N] PLAN.json
  stackmigrate generate [-out DIR] PLAN.json
  stackmigrate version

PLAN.json is the output of "terraform show -json" for a saved plan or for the
current state. Use - to read it from stdin.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

// errBelowThreshold makes assess exit with 2, so CI can tell "the tool
// failed" (1) apart from "the readiness is too low" (2).
var errBelowThreshold = errors.New("readiness below threshold")

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 1
	}
	var err error
	switch args[0] {
	case "assess":
		err = assess(args[1:], stdin, stdout)
	case "generate":
		err = gen(args[1:], stdin, stdout)
	case "version":
		fmt.Fprintln(stdout, version)
	case "-h", "-help", "--help", "help":
		fmt.Fprint(stdout, usage)
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n%s", args[0], usage)
		return 1
	}
	switch {
	case err == nil:
		return 0
	case errors.Is(err, errBelowThreshold):
		fmt.Fprintln(stderr, "stackmigrate:", err)
		return 2
	case errors.Is(err, flag.ErrHelp):
		return 0
	default:
		fmt.Fprintln(stderr, "stackmigrate:", err)
		return 1
	}
}

func assess(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("assess", flag.ContinueOnError)
	format := fs.String("format", "text", "output format: text, markdown or json")
	minScore := fs.Int("min-readiness", 0, "exit with status 2 if readiness is below this percentage")
	if err := fs.Parse(args); err != nil {
		return err
	}
	res, err := load(fs.Args(), stdin)
	if err != nil {
		return err
	}
	switch *format {
	case "text":
		err = report.Text(stdout, res)
	case "markdown", "md":
		err = report.Markdown(stdout, res)
	case "json":
		err = report.JSON(stdout, res)
	default:
		return fmt.Errorf("unknown format %q", *format)
	}
	if err != nil {
		return err
	}
	if res.Score() < *minScore {
		return fmt.Errorf("%w: %d%% < %d%%", errBelowThreshold, res.Score(), *minScore)
	}
	return nil
}

func gen(args []string, stdin io.Reader, stdout io.Writer) error {
	fs := flag.NewFlagSet("generate", flag.ContinueOnError)
	out := fs.String("out", "stackit", "directory for the generated OpenTofu files")
	if err := fs.Parse(args); err != nil {
		return err
	}
	res, err := load(fs.Args(), stdin)
	if err != nil {
		return err
	}
	written, err := generate.Write(*out, res)
	if err != nil {
		return err
	}
	reportPath := filepath.Join(*out, "MIGRATION.md")
	f, err := os.OpenFile(reportPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600) //nolint:gosec // path chosen by the user
	if err != nil {
		return err
	}
	if err := report.Markdown(f, res); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := report.Text(stdout, res); err != nil {
		return err
	}
	fmt.Fprintln(stdout)
	for _, p := range append(written, reportPath) {
		fmt.Fprintln(stdout, "wrote", p)
	}
	fmt.Fprintf(stdout, "\nnext: cd %s && tofu init && tofu validate, then work through the TODO comments\n", *out)
	return nil
}

func load(args []string, stdin io.Reader) (*mapping.Result, error) {
	if len(args) != 1 {
		return nil, errors.New("expected exactly one PLAN.json argument (or - for stdin)")
	}
	var r io.Reader = stdin
	if args[0] != "-" {
		f, err := os.Open(args[0]) //nolint:gosec // reading the file the user named is the point
		if err != nil {
			return nil, err
		}
		defer func() { _ = f.Close() }()
		r = f
	}
	plan, err := tfplan.Read(r)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", args[0], err)
	}
	return mapping.Map(plan), nil
}
