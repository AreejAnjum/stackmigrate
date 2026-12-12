// Package report renders the mapping result for people (text, Markdown) and
// for tools (JSON).
package report

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
	"strings"
	"text/tabwriter"

	"github.com/AreejAnjum/stackmigrate/internal/mapping"
)

var statusOrder = []mapping.Status{mapping.Direct, mapping.Absorbed, mapping.Partial, mapping.Manual}

// Text writes a terminal friendly summary and table.
func Text(w io.Writer, res *mapping.Result) error {
	counts := res.Counts()
	fmt.Fprintf(w, "Readiness: %d%%   (%d resources: %s)\n", res.Score(), len(res.Findings), countLine(counts))
	fmt.Fprintf(w, "Region:    %s -> STACKIT %s (%s)\n\n", orUnknown(res.AWSRegion), res.Region, res.RegionNote)

	tw := tabwriter.NewWriter(w, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "STATUS\tAWS RESOURCE\tSTACKIT")
	for _, f := range sorted(res.Findings) {
		fmt.Fprintf(tw, "%s\t%s\t%s\n", f.Status, f.Address, f.Target)
	}
	if err := tw.Flush(); err != nil {
		return err
	}

	var manual []mapping.Finding
	for _, f := range res.Findings {
		if f.Status == mapping.Manual {
			manual = append(manual, f)
		}
	}
	if len(manual) > 0 {
		fmt.Fprintf(w, "\nNeeds a decision (%d):\n", len(manual))
		for _, f := range manual {
			fmt.Fprintf(w, "  %s: %s\n", f.Address, strings.Join(f.Notes, "; "))
		}
	}
	return nil
}

// Markdown writes a migration report that can be committed next to the
// generated code.
func Markdown(w io.Writer, res *mapping.Result) error {
	counts := res.Counts()
	var b strings.Builder
	fmt.Fprintf(&b, "# Migration report\n\n")
	fmt.Fprintf(&b, "**Readiness: %d%%** across %d resources (%s).\n\n", res.Score(), len(res.Findings), countLine(counts))
	fmt.Fprintf(&b, "Region: `%s` to STACKIT `%s`. %s.\n\n", orUnknown(res.AWSRegion), res.Region, res.RegionNote)
	b.WriteString("Readiness counts direct and absorbed resources fully and partial ones half. ")
	b.WriteString("It measures how much of the infrastructure code is covered, not how long the migration takes: ")
	b.WriteString("data copies and application changes are listed in the notes.\n\n")

	for _, s := range statusOrder {
		group := filter(res.Findings, s)
		if len(group) == 0 {
			continue
		}
		fmt.Fprintf(&b, "## %s (%d)\n\n%s\n\n", title(s), len(group), describe(s))
		b.WriteString("| AWS resource | STACKIT | Notes |\n|---|---|---|\n")
		for _, f := range group {
			fmt.Fprintf(&b, "| `%s` | %s | %s |\n", f.Address, f.Target, escape(strings.Join(f.Notes, "<br>")))
		}
		b.WriteString("\n")
	}
	_, err := io.WriteString(w, b.String())
	return err
}

// JSON writes the findings and summary as JSON.
func JSON(w io.Writer, res *mapping.Result) error {
	out := struct {
		AWSRegion string            `json:"aws_region"`
		Region    string            `json:"stackit_region"`
		Score     int               `json:"readiness"`
		Counts    map[string]int    `json:"counts"`
		Findings  []mapping.Finding `json:"findings"`
	}{res.AWSRegion, res.Region, res.Score(), map[string]int{}, res.Findings}
	for s, n := range res.Counts() {
		out.Counts[string(s)] = n
	}
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(out)
}

func countLine(c map[mapping.Status]int) string {
	parts := make([]string, 0, len(statusOrder))
	for _, s := range statusOrder {
		if c[s] > 0 {
			parts = append(parts, fmt.Sprintf("%d %s", c[s], s))
		}
	}
	return strings.Join(parts, ", ")
}

func sorted(fs []mapping.Finding) []mapping.Finding {
	rank := map[mapping.Status]int{}
	for i, s := range statusOrder {
		rank[s] = i
	}
	out := append([]mapping.Finding(nil), fs...)
	sort.SliceStable(out, func(i, j int) bool { return rank[out[i].Status] < rank[out[j].Status] })
	return out
}

func filter(fs []mapping.Finding, s mapping.Status) []mapping.Finding {
	var out []mapping.Finding
	for _, f := range fs {
		if f.Status == s {
			out = append(out, f)
		}
	}
	return out
}

func title(s mapping.Status) string {
	switch s {
	case mapping.Direct:
		return "Generated, ready to apply"
	case mapping.Absorbed:
		return "Not needed on STACKIT"
	case mapping.Partial:
		return "Generated, needs follow-up"
	default:
		return "Needs a decision"
	}
}

func describe(s mapping.Status) string {
	switch s {
	case mapping.Direct:
		return "These have a one to one STACKIT resource in `main.tf`."
	case mapping.Absorbed:
		return "STACKIT covers these as part of another resource or the platform."
	case mapping.Partial:
		return "These are in `main.tf`, but data has to be copied or a value checked. Look for `TODO` comments."
	case mapping.Manual:
		return "Nothing was generated for these. Each note suggests the STACKIT service to use."
	}
	return ""
}

func escape(s string) string { return strings.ReplaceAll(s, "|", "\\|") }

func orUnknown(s string) string {
	if s == "" {
		return "unknown"
	}
	return s
}
